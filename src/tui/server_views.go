package tui

import (
	"fmt"
	"strings"

	"ctrwatch/src/config"

	"github.com/charmbracelet/lipgloss"
)

func (m *Model) viewServers(bodyHeight, panelW int) string {
	innerW := max(panelW-2, 1)
	if m.setupActive {
		return m.viewConfigSetup(bodyHeight, innerW)
	}
	color := panelColors[viewServers]
	bStyle := lipgloss.NewStyle().Foreground(color)
	vl := bStyle.Render("│")
	hl := bStyle.Render(strings.Repeat("─", innerW))
	top, bottom := boxBorder(" Servers ", innerW)
	top, bottom = bStyle.Render(top), bStyle.Render(bottom)
	header := fmt.Sprintf("%-14s %-18s %-24s %-6s %s", "TAG", "HOST", "SOCKET", "STATUS", "CONTAINERS")
	body := []string{
		vl + lipgloss.NewStyle().Width(innerW).Render(truncate(header, innerW)) + vl,
		vl + lipgloss.NewStyle().Width(innerW).Render(hl) + vl,
	}
	start, end := visibleRange(len(m.servers)+1, m.pageSize(), m.selected)
	for i := start; i < end; i++ {
		if i == len(m.servers) {
			marker := "  "
			if i == m.selected {
				marker = "● "
			}
			body = append(body, vl+lipgloss.NewStyle().Width(innerW).Render(marker+"＋ Add server")+vl)
			continue
		}
		s := m.servers[i]
		host := s.Host
		if host == "" {
			host = "localhost"
		}
		st := serverStatusIcon(m.serverStates[i])
		marker := "  "
		if i == m.selected {
			marker = "● "
		}
		row := fmt.Sprintf("%s%-14s %-18s %-24s  %-6s %s", marker, tagName(s), host, truncate(s.Socket, 24), st, strings.Join(s.Containers, ", "))
		body = append(body, vl+lipgloss.NewStyle().Width(innerW).Render(truncate(row, innerW))+vl)
	}
	if m.selected < len(m.serverStates) && m.serverStates[m.selected].err != "" {
		body = append(body, vl+lipgloss.NewStyle().Width(innerW).Foreground(lipgloss.Color("9")).Render(truncate("last error: "+m.serverStates[m.selected].err, innerW))+vl)
	}
	body = padBody(body, innerW, bodyHeight, vl)
	body = append([]string{top}, body...)
	body = append(body, bottom)
	return strings.Join(body, "\n")
}

func serverStatusIcon(state serverState) string {
	status := state.status
	if len(state.sessions) > 0 && state.sessions[0] != nil {
		status = state.sessions[0].State()
	}
	switch status {
	case "connected":
		return "●"
	case "connecting":
		return "⋯"
	case "reconnecting":
		return "↻"
	case "error":
		return "✕"
	case "failed":
		return "!"
	default:
		return "○"
	}
}

func (m *Model) viewConfigSetup(bodyHeight, innerW int) string {
	if m.setupContainerPicker {
		return m.viewContainerPicker(bodyHeight, innerW)
	}
	labels := []string{"Tag", "Host", "Socket", "Containers"}
	lines := make([]string, 0, bodyHeight)
	lineStyle := lipgloss.NewStyle().Foreground(panelColors[m.view])
	var title string
	if m.setupEditIdx >= 0 {
		s := m.servers[m.setupEditIdx]
		host := s.Host
		if host == "" {
			host = "localhost"
		}
		title = lipgloss.NewStyle().Bold(true).Render("✎ Edit server") + fmt.Sprintf("  %s (%d containers)", host, len(s.Containers))
	} else {
		title = lipgloss.NewStyle().Bold(true).Render("＋ Add server")
	}
	lines = append(lines, title)
	lines = append(lines, lineStyle.Render(strings.Repeat("─", innerW)))
	for i, label := range labels {
		marker := "  "
		if i == m.setupField {
			marker = "● "
		}
		field := lipgloss.NewStyle().Width(max(innerW-2, 1)).Render(
			marker + label + ": " + m.setupInputs[i].View())
		lines = append(lines, field)
	}

	if m.setupField == 2 && len(m.detectedSocks) > 0 && config.IsLocalHost(m.setupInputs[1].Value()) {
		lines = append(lines, lipgloss.NewStyle().Foreground(lipgloss.Color("8")).Render(
			"   detected: "+strings.Join(m.detectedSocks, ", ")))
	}
	if m.setupField == 1 && len(m.setupHosts) > 0 {
		lines = append(lines, lipgloss.NewStyle().Foreground(lipgloss.Color("8")).Render(
			fmt.Sprintf("   SSH aliases: %d available (ctrl+a to cycle)", len(m.setupHosts))))
	}
	if m.setupMessage != "" {
		lines = append(lines, "")
		lines = append(lines, m.setupMessage)
	}
	lines = append(lines, "")
	lines = append(lines, lipgloss.NewStyle().Italic(true).Foreground(lipgloss.Color("8")).
		Render("tab next · ctrl+a aliases · ctrl+p discover · enter save · esc cancel"))
	return padLines(lines, bodyHeight, innerW)
}

func (m *Model) viewContainerPicker(bodyHeight, innerW int) string {
	lines := []string{lipgloss.NewStyle().Bold(true).Render("Select containers"), ""}
	start, end := visibleRange(len(m.setupContainerNames), m.pageSize(), m.setupContainerIdx)
	for i := start; i < end; i++ {
		marker := "  "
		if i == m.setupContainerIdx {
			marker = "● "
		}
		checked := "[ ]"
		if m.setupContainerOn[m.setupContainerNames[i]] {
			checked = "[x]"
		}
		lines = append(lines, fmt.Sprintf("%s%s %s", marker, checked, m.setupContainerNames[i]))
	}
	lines = append(lines, "", "↑↓ select · PgUp/PgDn page · d toggle · enter apply · esc cancel")
	return padLines(lines, bodyHeight, innerW)
}

func padLines(lines []string, height, width int) string {
	style := lipgloss.NewStyle().Width(width)
	for i := range lines {
		lines[i] = style.Render(truncate(lines[i], width))
	}
	for len(lines) < height {
		lines = append(lines, style.Render(""))
	}
	if len(lines) > height {
		lines = lines[:height]
	}
	return strings.Join(lines, "\n")
}
