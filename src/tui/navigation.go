package tui

import (
	"slices"

	tea "github.com/charmbracelet/bubbletea"
)

const logPanelHeight = 5

func (m *Model) updateKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.setupActive {
		return m.updateSetup(msg)
	}
	switch msg.String() {
	case "q", "ctrl+c":
		m.disconnectAll()
		m.cancel()
		return m, tea.Quit
	case "esc":
		m.focused = false
		m.logSelectorOpen = false
		return m, tea.ClearScreen
	case "down":
		m.moveSelection(1)
		return m, m.onContainerChanged()
	case "up":
		m.moveSelection(-1)
		return m, m.onContainerChanged()
	case "pgdown":
		return m, m.movePage(1)
	case "pgup":
		return m, m.movePage(-1)
	case "right":
		m.view = (m.view + 1) % viewCount
		return m, m.onViewChanged()
	case "left":
		m.view = (m.view + viewCount - 1) % viewCount
		return m, m.onViewChanged()
	case "enter":
		return m.handleEnter()
	case "m":
		if m.view == viewLogs && !m.focused {
			m.logSelectorOpen = !m.logSelectorOpen
		}
	case "s":
		if m.view != viewServers {
			m.view = viewServers
			return m, m.onViewChanged()
		}
	case "e":
		if m.view == viewServers {
			if m.selected < len(m.servers) {
				m.startEditSetup(m.selected)
			} else {
				m.startSetup()
			}
		}
	case "d":
		m.handleToggle()
	}
	return m, nil
}

func (m *Model) moveSelection(dir int) {
	if m.view == viewServers {
		total := len(m.servers) + 1
		m.selected = (m.selected + dir + total) % total
		return
	}
	if len(m.containers) == 0 {
		return
	}
	if m.view == viewLogs && (!m.logSelectorOpen || m.focused) {
		m.selected = m.nextEnabled(dir)
		return
	}
	m.selected = (m.selected + dir + len(m.containers)) % len(m.containers)
}

func (m *Model) handleEnter() (tea.Model, tea.Cmd) {
	if m.view != viewServers {
		m.focused = !m.focused
		return m, tea.ClearScreen
	}
	if m.selected == len(m.servers) {
		m.startSetup()
		return m, nil
	}
	idx := m.selected
	if idx < 0 || idx >= len(m.serverStates) {
		return m, nil
	}
	state := &m.serverStates[idx]
	if state.status != "" && state.status != "error" && state.status != "failed" {
		return m, nil
	}
	m.removeServerContainers(idx)
	state.status = "connecting"
	state.err = ""
	state.containerStart = -1
	state.containerCount = 0
	return m, m.connectToServer(idx)
}

func (m *Model) handleToggle() {
	if m.view == viewServers {
		if m.selected < len(m.servers) && m.serverStates[m.selected].status == "connected" {
			m.disconnectServer(m.selected)
		}
		return
	}
	if m.view != viewLogs || len(m.containers) == 0 {
		return
	}
	name := m.containers[m.selected]
	m.disabled[name] = !m.disabled[name]
	if !m.logSelectorOpen && m.disabled[name] {
		m.selected = m.nextEnabled(1)
	}
}

func (m *Model) clampSelected() {
	if m.view == viewServers {
		m.focused = false
		m.selected = min(m.selected, len(m.servers))
		return
	}
	if m.focused && (m.selected < 0 || m.selected >= len(m.containers)) {
		m.focused = false
	}
	if len(m.containers) == 0 {
		m.selected = 0
		m.focused = false
	} else if m.selected >= len(m.containers) {
		m.selected = len(m.containers) - 1
	}
}

func (m *Model) nextEnabled(dir int) int {
	n := len(m.containers)
	if n == 0 {
		return 0
	}
	for i := 1; i < n; i++ {
		idx := (m.selected + dir*i + n) % n
		if !m.disabled[m.containers[idx]] {
			return idx
		}
	}
	return m.selected
}

func (m *Model) pageSize() int {
	bodyHeight := max(m.height-4, 1)
	switch m.view {
	case viewLogs:
		if m.logSelectorOpen && !m.focused {
			return max(bodyHeight-3, 1)
		}
		return max(bodyHeight/logPanelHeight, 1)
	case viewServers:
		return max(bodyHeight-4, 1)
	default:
		return max(bodyHeight-3, 1)
	}
}

func (m *Model) movePage(dir int) tea.Cmd {
	if dir == 0 {
		return nil
	}
	if m.view == viewLogs && (!m.logSelectorOpen || m.focused) {
		enabled := make([]int, 0, len(m.containers))
		for i, name := range m.containers {
			if !m.disabled[name] {
				enabled = append(enabled, i)
			}
		}
		if len(enabled) == 0 {
			return nil
		}
		pos := slices.Index(enabled, m.selected)
		if pos < 0 {
			pos = 0
		}
		pos = max(0, min(pos+dir*m.pageSize(), len(enabled)-1))
		m.selected = enabled[pos]
		return m.onContainerChanged()
	}

	total := len(m.containers)
	if m.view == viewServers {
		total = len(m.servers) + 1
	}
	if total == 0 {
		return nil
	}
	m.selected = max(0, min(m.selected+dir*m.pageSize(), total-1))
	return m.onContainerChanged()
}

func (m *Model) onContainerChanged() tea.Cmd {
	switch m.view {
	case viewPS:
		return m.fetchContainers()
	case viewStats:
		return tea.Batch(m.fetchInspect(), m.fetchDiff(), m.fetchTop())
	}
	return nil
}

func (m *Model) onViewChanged() tea.Cmd {
	switch m.view {
	case viewPS:
		m.containersInfo = nil
		return m.fetchContainers()
	case viewStats:
		m.inspect = nil
		m.diff = nil
		m.top = nil
		return tea.Batch(m.fetchInspect(), m.fetchDiff(), m.fetchTop())
	}
	return nil
}
