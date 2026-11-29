// Package tui is the Bubble Tea front-end for zotify. It replaces
// the old number-menu interactive flow with a keyboard-driven TUI
// that has consistent back/cancel handling on every screen.
//
// Screens:
//
//	menu     → search / paste URL / liked / followed / quit
//	search   → text input (esc → menu)
//	results  → list of hits (esc → search, enter → action)
//	action   → download / back (esc → results)
//	progress → live status (esc/enter → menu when finished)
//
// ctrl+c quits from anywhere.
package tui

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"runtime/debug"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/snehilshah/laya/services/api/internal/download"
	"github.com/snehilshah/laya/services/api/internal/spotifyurl"
	"github.com/snehilshah/laya/services/api/internal/webapi"
)

// Deps holds the runtime collaborators the TUI talks to.
type Deps struct {
	API *webapi.Client
	Mgr *download.Manager
	// LogPath is the file the logger writes to; we tail it to show
	// live progress on the download screen.
	LogPath string
}

// Run starts the TUI event loop. It blocks until the user quits.
func Run(ctx context.Context, deps Deps) error {
	m := newRoot(ctx, deps)
	_, err := tea.NewProgram(m, tea.WithAltScreen()).Run()
	return err
}

type screen int

const (
	screenMenu screen = iota
	screenSearch
	screenResults
	screenAction
	screenProgress
)

type root struct {
	ctx  context.Context
	deps Deps

	scr screen

	menu     menuModel
	search   searchModel
	results  resultsModel
	action   actionModel
	progress progressModel

	selected hit
	err      string

	tail     *bufio.Reader
	tailFile *os.File
}

func newRoot(ctx context.Context, deps Deps) *root {
	return &root{
		ctx:     ctx,
		deps:    deps,
		menu:    newMenu(),
		search:  newSearch(),
		results: newResults(),
		action:  newAction(),
	}
}

func (m *root) Init() tea.Cmd {
	if m.deps.LogPath == "" {
		return nil
	}
	// Open the log file for tailing. Seek to end so we only see lines
	// produced after the TUI starts.
	return func() tea.Msg {
		f, err := os.Open(m.deps.LogPath)
		if err != nil {
			return nil
		}
		_, _ = f.Seek(0, io.SeekEnd)
		return tailReadyMsg{rd: bufio.NewReader(f), f: f}
	}
}

// tailCmd reads the next available log line, returning a logLineMsg.
// If no data is currently available it sleeps briefly to avoid a busy
// loop. The Update handler re-issues this command after every line.
func (m *root) tailCmd() tea.Cmd {
	rd := m.tail
	return func() tea.Msg {
		line, err := rd.ReadString('\n')
		if err == nil {
			return logLineMsg(strings.TrimRight(line, "\n"))
		}
		// no full line yet → back off and retry
		time.Sleep(200 * time.Millisecond)
		return logLineMsg("")
	}
}

// ---- async message types -----------------------------------------

type searchDoneMsg struct {
	hits   []hit
	header string
	err    error
}

type downloadDoneMsg struct{ err error }

// logLineMsg carries one new log line tailed from the log file. We
// post these to the progress screen so the user sees what is happening.
type logLineMsg string

type tailReadyMsg struct {
	rd *bufio.Reader
	f  *os.File
}

// ---- Bubble Tea Update --------------------------------------------

func (m *root) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	// global: ctrl+c always quits
	if key, ok := msg.(tea.KeyMsg); ok {
		if key.String() == "ctrl+c" {
			return m, tea.Quit
		}
	}

	// async results route directly regardless of current screen
	switch v := msg.(type) {
	case searchDoneMsg:
		if v.err != nil {
			m.err = v.err.Error()
			m.scr = screenSearch
			return m, nil
		}
		m.goResults(v.hits, v.header)
		return m, nil
	case downloadDoneMsg:
		m.progress.done = true
		if v.err != nil {
			m.progress.err = v.err.Error()
		}
		return m, nil
	case logLineMsg:
		if s := string(v); s != "" && m.scr == screenProgress && !m.progress.done {
			m.progress.append(s)
		}
		if m.tail != nil {
			return m, m.tailCmd()
		}
		return m, nil
	case tailReadyMsg:
		m.tail = v.rd
		m.tailFile = v.f
		return m, m.tailCmd()
	}

	switch m.scr {
	case screenMenu:
		return m.updateMenu(msg)
	case screenSearch:
		return m.updateSearch(msg)
	case screenResults:
		return m.updateResults(msg)
	case screenAction:
		return m.updateAction(msg)
	case screenProgress:
		return m.updateProgress(msg)
	}
	return m, nil
}

// ---- Bubble Tea View ----------------------------------------------

func (m *root) View() string {
	var body string
	switch m.scr {
	case screenMenu:
		body = m.menu.View()
	case screenSearch:
		body = m.search.View()
	case screenResults:
		body = m.results.View()
	case screenAction:
		body = m.action.viewFor(m.selected)
	case screenProgress:
		body = m.progress.View()
	}
	if m.err != "" {
		body += "\n" + errorStyle.Render(m.err)
	}
	return body
}

// ---- routing helpers ----------------------------------------------

func (m *root) goMenu() {
	m.scr = screenMenu
	m.err = ""
}

func (m *root) goSearch() {
	m.scr = screenSearch
	m.err = ""
	m.search.reset()
}

func (m *root) goResults(hits []hit, header string) {
	m.scr = screenResults
	m.err = ""
	m.results.setHits(hits, header)
}

func (m *root) goAction(h hit) {
	m.scr = screenAction
	m.err = ""
	m.selected = h
	m.action.cursor = 0
}

func (m *root) goProgress(label string) {
	m.scr = screenProgress
	m.err = ""
	m.progress = newProgress(label)
}

// ---- per-screen update --------------------------------------------

func (m *root) updateMenu(msg tea.Msg) (tea.Model, tea.Cmd) {
	if v, ok := msg.(tea.KeyMsg); ok {
		switch v.String() {
		case "q", "esc":
			return m, tea.Quit
		case "up", "k":
			m.menu.up()
		case "down", "j":
			m.menu.down()
		case "enter":
			return m.runMenuAction()
		}
	}
	return m, nil
}

func (m *root) runMenuAction() (tea.Model, tea.Cmd) {
	switch m.menu.choice() {
	case "Search":
		m.goSearch()
	case "Paste Spotify URL":
		m.goSearch()
		m.search.urlMode = true
	case "Liked Songs":
		m.goProgress("Liked Songs")
		return m, m.downloadCmd(func(ctx context.Context) error {
			return m.deps.Mgr.Liked(ctx)
		})
	case "Followed Artists":
		m.goProgress("Followed Artists")
		return m, m.downloadCmd(func(ctx context.Context) error {
			return m.deps.Mgr.Followed(ctx)
		})
	case "Quit":
		return m, tea.Quit
	}
	return m, nil
}

func (m *root) updateSearch(msg tea.Msg) (tea.Model, tea.Cmd) {
	if v, ok := msg.(tea.KeyMsg); ok {
		switch v.String() {
		case "esc":
			m.goMenu()
			return m, nil
		case "enter":
			q := strings.TrimSpace(m.search.value())
			if q == "" {
				return m, nil
			}
			if m.search.urlMode {
				return m, m.handleURL(q)
			}
			return m, m.runSearchCmd(q)
		}
	}
	var cmd tea.Cmd
	m.search.input, cmd = m.search.input.Update(msg)
	return m, cmd
}

func (m *root) updateResults(msg tea.Msg) (tea.Model, tea.Cmd) {
	if v, ok := msg.(tea.KeyMsg); ok {
		switch v.String() {
		case "esc", "backspace":
			m.goSearch()
			return m, nil
		case "up", "k":
			m.results.up()
		case "down", "j":
			m.results.down()
		case "enter":
			h, ok := m.results.current()
			if !ok {
				return m, nil
			}
			m.goAction(h)
		}
	}
	return m, nil
}

func (m *root) updateAction(msg tea.Msg) (tea.Model, tea.Cmd) {
	if v, ok := msg.(tea.KeyMsg); ok {
		switch v.String() {
		case "esc", "backspace":
			m.scr = screenResults
			return m, nil
		case "up", "k":
			m.action.up()
		case "down", "j":
			m.action.down()
		case "enter":
			switch m.action.choice() {
			case "Download":
				m.goProgress(m.selected.label())
				h := m.selected
				return m, m.downloadCmd(func(ctx context.Context) error {
					return m.runDownload(ctx, h)
				})
			case "Back":
				m.scr = screenResults
				return m, nil
			}
		}
	}
	return m, nil
}

func (m *root) updateProgress(msg tea.Msg) (tea.Model, tea.Cmd) {
	if v, ok := msg.(tea.KeyMsg); ok {
		switch v.String() {
		case "esc", "enter", "q":
			if m.progress.done {
				m.goMenu()
			}
		}
	}
	return m, nil
}

// ---- async commands -----------------------------------------------

func (m *root) runSearchCmd(q string) tea.Cmd {
	api := m.deps.API
	ctx := m.ctx
	return func() (msg tea.Msg) {
		defer func() {
			if r := recover(); r != nil {
				msg = searchDoneMsg{err: fmt.Errorf("search panic: %v\n%s", r, debug.Stack())}
			}
		}()
		res, err := api.Search(ctx, q, "track,album,artist,playlist", 10)
		if err != nil {
			return searchDoneMsg{err: err}
		}
		return searchDoneMsg{hits: hitsFromSearch(res), header: "results for: " + q}
	}
}

func (m *root) handleURL(s string) tea.Cmd {
	ref, err := spotifyurl.Parse(s)
	if err != nil {
		m.err = err.Error()
		return nil
	}
	h := hit{Kind: string(ref.Kind), ID: ref.ID, Name: s}
	m.goAction(h)
	return nil
}

func (m *root) downloadCmd(fn func(context.Context) error) tea.Cmd {
	ctx := m.ctx
	return func() (msg tea.Msg) {
		defer func() {
			if r := recover(); r != nil {
				msg = downloadDoneMsg{err: fmt.Errorf("panic: %v\n%s", r, debug.Stack())}
			}
		}()
		err := fn(ctx)
		return downloadDoneMsg{err: err}
	}
}

func (m *root) runDownload(ctx context.Context, h hit) error {
	switch spotifyurl.Kind(h.Kind) {
	case spotifyurl.KindTrack:
		return m.deps.Mgr.Track(ctx, h.ID, nil)
	case spotifyurl.KindAlbum:
		return m.deps.Mgr.Album(ctx, h.ID)
	case spotifyurl.KindArtist:
		return m.deps.Mgr.Artist(ctx, h.ID)
	case spotifyurl.KindPlaylist:
		return m.deps.Mgr.Playlist(ctx, h.ID)
	}
	return fmt.Errorf("unsupported kind: %s", h.Kind)
}
