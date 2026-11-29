package tui

import "github.com/charmbracelet/lipgloss"

var (
	colorAccent  = lipgloss.Color("#1DB954") // Spotify green
	colorMuted   = lipgloss.Color("241")
	colorDanger  = lipgloss.Color("196")
	colorWarn    = lipgloss.Color("214")
	colorSuccess = lipgloss.Color("46")

	titleStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(colorAccent).
			Padding(0, 1).
			MarginBottom(1)

	helpStyle = lipgloss.NewStyle().
			Foreground(colorMuted).
			MarginTop(1)

	selectedStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(colorAccent)

	itemStyle = lipgloss.NewStyle().PaddingLeft(2)

	kindBadge = map[string]lipgloss.Style{
		"track":    lipgloss.NewStyle().Foreground(lipgloss.Color("39")).Bold(true),
		"album":    lipgloss.NewStyle().Foreground(lipgloss.Color("141")).Bold(true),
		"artist":   lipgloss.NewStyle().Foreground(lipgloss.Color("213")).Bold(true),
		"playlist": lipgloss.NewStyle().Foreground(lipgloss.Color("220")).Bold(true),
	}

	errorStyle = lipgloss.NewStyle().
			Foreground(colorDanger).
			Bold(true)

	statusStyle = lipgloss.NewStyle().
			Foreground(colorSuccess)

	warnStyle = lipgloss.NewStyle().
			Foreground(colorWarn)

	boxStyle = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(colorAccent).
			Padding(1, 2)
)

func badge(kind string) string {
	if s, ok := kindBadge[kind]; ok {
		return s.Render("[" + kind + "]")
	}
	return "[" + kind + "]"
}
