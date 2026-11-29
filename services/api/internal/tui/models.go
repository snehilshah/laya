package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
)

// ---- main menu ----------------------------------------------------

type menuModel struct {
	items  []string
	cursor int
}

func newMenu() menuModel {
	return menuModel{
		items: []string{
			"Search",
			"Paste Spotify URL",
			"Liked Songs",
			"Followed Artists",
			"Quit",
		},
	}
}

func (m *menuModel) up() {
	if m.cursor > 0 {
		m.cursor--
	}
}
func (m *menuModel) down() {
	if m.cursor < len(m.items)-1 {
		m.cursor++
	}
}
func (m *menuModel) choice() string { return m.items[m.cursor] }

func (m menuModel) View() string {
	var b strings.Builder
	b.WriteString(titleStyle.Render("♪ zotify") + "\n")
	for i, it := range m.items {
		cursor := "  "
		line := itemStyle.Render(it)
		if i == m.cursor {
			cursor = "▶ "
			line = selectedStyle.Render(it)
		}
		fmt.Fprintf(&b, "%s%s\n", cursor, line)
	}
	b.WriteString(helpStyle.Render("\n↑/↓ move · enter select · q/esc quit"))
	return b.String()
}

// ---- search -------------------------------------------------------

type searchModel struct {
	input   textinput.Model
	urlMode bool // true = paste URL, false = search query
}

func newSearch() searchModel {
	ti := textinput.New()
	ti.Placeholder = "type to search Spotify..."
	ti.Focus()
	ti.CharLimit = 256
	ti.Width = 60
	return searchModel{input: ti}
}

func (m *searchModel) reset() {
	m.input.SetValue("")
	m.input.Focus()
	m.urlMode = false
}

func (m *searchModel) value() string { return m.input.Value() }

func (m searchModel) View() string {
	title := "search"
	hint := "type a query, press enter to search"
	if m.urlMode {
		title = "paste URL"
		hint = "paste a Spotify URL or URI"
		m.input.Placeholder = "https://open.spotify.com/track/..."
	}
	return titleStyle.Render("♪ "+title) + "\n" +
		m.input.View() + "\n" +
		helpStyle.Render(hint+" · esc back · ctrl+c quit")
}

// ---- results ------------------------------------------------------

type resultsModel struct {
	hits   []hit
	header string
	cursor int
	page   int // for paging if list grows
}

func newResults() resultsModel { return resultsModel{} }

func (m *resultsModel) setHits(h []hit, header string) {
	m.hits = h
	m.header = header
	m.cursor = 0
}

func (m *resultsModel) up() {
	if m.cursor > 0 {
		m.cursor--
	}
}
func (m *resultsModel) down() {
	if m.cursor < len(m.hits)-1 {
		m.cursor++
	}
}
func (m *resultsModel) current() (hit, bool) {
	if len(m.hits) == 0 {
		return hit{}, false
	}
	return m.hits[m.cursor], true
}

func (m resultsModel) View() string {
	var b strings.Builder
	b.WriteString(titleStyle.Render("♪ " + m.header))
	b.WriteString("\n")
	if len(m.hits) == 0 {
		b.WriteString(warnStyle.Render("no results"))
		b.WriteString("\n")
	}
	for i, h := range m.hits {
		cursor := "  "
		line := fmt.Sprintf("%s %s", badge(h.Kind), h.label())
		if i == m.cursor {
			cursor = "▶ "
			line = selectedStyle.Render(line)
		} else {
			line = itemStyle.Render(line)
		}
		fmt.Fprintf(&b, "%s%s\n", cursor, line)
	}
	b.WriteString(helpStyle.Render("\n↑/↓ move · enter select · esc back"))
	return b.String()
}

// ---- action menu --------------------------------------------------

type actionModel struct {
	items  []string
	cursor int
}

func newAction() actionModel {
	return actionModel{items: []string{"Download", "Back"}}
}

func (m *actionModel) up() {
	if m.cursor > 0 {
		m.cursor--
	}
}
func (m *actionModel) down() {
	if m.cursor < len(m.items)-1 {
		m.cursor++
	}
}
func (m *actionModel) choice() string { return m.items[m.cursor] }

func (m actionModel) viewFor(h hit) string {
	var b strings.Builder
	b.WriteString(titleStyle.Render("♪ "+badge(h.Kind)+" "+h.label()) + "\n")
	for i, it := range m.items {
		cursor := "  "
		line := itemStyle.Render(it)
		if i == m.cursor {
			cursor = "▶ "
			line = selectedStyle.Render(it)
		}
		fmt.Fprintf(&b, "%s%s\n", cursor, line)
	}
	b.WriteString(helpStyle.Render("\n↑/↓ move · enter select · esc back"))
	return b.String()
}

// ---- progress -----------------------------------------------------

type progressModel struct {
	label string
	lines []string
	done  bool
	err   string
}

func newProgress(label string) progressModel {
	return progressModel{label: label}
}

func (m *progressModel) append(line string) {
	m.lines = append(m.lines, line)
	if len(m.lines) > 200 {
		m.lines = m.lines[len(m.lines)-200:]
	}
}

func (m progressModel) View() string {
	var b strings.Builder
	b.WriteString(titleStyle.Render("♪ downloading: " + m.label))
	b.WriteString("\n")
	for _, ln := range m.lines {
		b.WriteString(ln + "\n")
	}
	if m.done {
		if m.err != "" {
			b.WriteString("\n" + errorStyle.Render("FAILED: "+m.err))
		} else {
			b.WriteString("\n" + statusStyle.Render("done."))
		}
		b.WriteString(helpStyle.Render("\nenter/esc back to menu · ctrl+c quit"))
	} else {
		b.WriteString(helpStyle.Render("\n(this may take a while) · ctrl+c cancel"))
	}
	return b.String()
}
