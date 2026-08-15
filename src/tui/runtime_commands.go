package tui

import (
	"context"
	"fmt"
	"slices"
	"time"

	"ctrwatch/src/config"
	"ctrwatch/src/runtime"
	"ctrwatch/src/ssh"

	tea "github.com/charmbracelet/bubbletea"
)

// ponytail: cached every 60s to avoid hammering the daemon.
// InspectContainer returns the full container metadata; its
// status and startedAt rarely change between polls.
type containerMeta struct {
	status    string
	startedAt time.Time
	fetchedAt time.Time
}

func (m *Model) serverStateTick() tea.Cmd {
	return tea.Tick(time.Second, func(time.Time) tea.Msg {
		return serverStateTickMsg{}
	})
}

func (m *Model) streamLogs(client *runtime.Client, key, name string) {
	ctx, cancel := context.WithCancel(m.ctx)
	m.streamMu.Lock()
	m.streamCancel[key] = cancel
	m.streamMu.Unlock()
	lines, errs := client.StreamLogs(ctx, name, m.logOpts)
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	var batch []runtime.LogLine

	for {
		select {
		case line, ok := <-lines:
			if !ok {
				if len(batch) > 0 {
					m.linesCh <- batch
				}
				goto done
			}
			line.Container = key
			batch = append(batch, line)
		case <-ticker.C:
			if len(batch) > 0 {
				m.linesCh <- batch
				batch = nil
			}
		case <-ctx.Done():
			return
		}
	}

done:
	if err := runtime.ReadStreamError(errs); err != nil {
		m.linesCh <- []runtime.LogLine{
			{Container: key, Text: fmt.Sprintf("error: %v", err)},
		}
	}
}

func (m *Model) pollStats() {
	if len(m.containers) == 0 || len(m.clients) == 0 {
		return
	}
	ticker := time.NewTicker(m.pollInterval)
	defer ticker.Stop()

	const refreshMeta = 60 * time.Second
	metaCache := map[string]*containerMeta{}

	loadMeta := func(i int, key, name string) {
		info, err := m.clients[i].InspectContainer(m.ctx, name)
		if err != nil {
			return
		}
		meta := &containerMeta{status: info.State.Status, fetchedAt: time.Now()}
		if info.State.Status == "running" && info.State.StartedAt != "" {
			t, err := time.Parse(time.RFC3339Nano, info.State.StartedAt)
			if err == nil {
				meta.startedAt = t
			}
		}
		metaCache[key] = meta
	}

	formatUptime := func(d time.Duration) string {
		h := int(d.Hours())
		if h > 24 {
			return fmt.Sprintf("%dd%dh", h/24, h%24)
		} else if h > 0 {
			return fmt.Sprintf("%dh%dm", h, int(d.Minutes())%60)
		}
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}

	fetch := func() {
		stats := make(map[string]*runtime.ContainerStats, len(m.containers))
		for i, key := range m.containers {
			if i >= len(m.clients) || m.clients[i] == nil {
				continue
			}
			name := m.containerName(i)
			s, err := m.clients[i].StatsContainer(m.ctx, name)
			if err != nil {
				stats[key] = &runtime.ContainerStats{Status: fmt.Sprintf("error: %v", err)}
				continue
			}
			meta := metaCache[key]
			if meta == nil || time.Since(meta.fetchedAt) > refreshMeta {
				loadMeta(i, key, name)
				meta = metaCache[key]
			}
			if meta != nil {
				s.Status = meta.status
				if !meta.startedAt.IsZero() {
					s.Uptime = formatUptime(time.Since(meta.startedAt))
				}
			}
			stats[key] = s
		}
		if len(stats) > 0 {
			select {
			case m.statsCh <- stats:
			case <-m.ctx.Done():
			}
		}
	}

	fetch()
	for {
		select {
		case <-ticker.C:
			fetch()
		case <-m.ctx.Done():
			return
		}
	}
}

func listenLogs(ch <-chan []runtime.LogLine) tea.Cmd {
	return func() tea.Msg {
		batch, ok := <-ch
		if !ok {
			return nil
		}
		return logBatchMsg(batch)
	}
}

func listenStats(ch <-chan map[string]*runtime.ContainerStats) tea.Cmd {
	return func() tea.Msg {
		s, ok := <-ch
		if !ok {
			return nil
		}
		return statsMsg{s}
	}
}

func (m *Model) connectToServer(serverIdx int) tea.Cmd {
	server := m.servers[serverIdx]
	return func() tea.Msg {
		endpoints, err := ssh.ResolveServer(server)

		if err != nil {
			return serverConnectMsg{serverIdx: serverIdx, server: server, err: err}
		}

		return serverConnectMsg{
			serverIdx: serverIdx,
			server:    server,
			endpoints: endpoints,
		}
	}
}

func (m *Model) applyServerConnect(msg serverConnectMsg) {
	if msg.serverIdx < 0 || msg.serverIdx >= len(m.servers) || !sameServer(m.servers[msg.serverIdx], msg.server) {
		msg.serverIdx = slices.IndexFunc(m.servers, func(server config.Server) bool {
			return sameServer(server, msg.server)
		})
	}
	if msg.serverIdx < 0 || msg.serverIdx >= len(m.serverStates) {
		return
	}
	if msg.err != nil {
		// TODO(tui): keep the previous server containers visible and label the
		// row stale instead of clearing everything on a transient SSH failure.
		m.serverStates[msg.serverIdx].status = "error"
		m.serverStates[msg.serverIdx].err = msg.err.Error()
		m.serverStates[msg.serverIdx].sessions = nil
		return
	}
	state := &m.serverStates[msg.serverIdx]
	state.sessions = nil
	for _, endpoint := range msg.endpoints {
		if endpoint.Session != nil {
			state.sessions = append(state.sessions, endpoint.Session)
		}
	}
	state.status = "connected"
	if len(state.sessions) > 0 {
		state.status = state.sessions[0].State()
	}
	state.err = ""
	state.containerStart = len(m.containers)
	state.containerCount = 0
	for _, endpoint := range msg.endpoints {
		for _, name := range endpoint.Containers {
			key := m.taggedContainerKey(tagName(msg.server), endpoint.Runtime, name)
			m.containers = append(m.containers, key)
			m.containerNames = append(m.containerNames, name)
			m.containerRuntimes = append(m.containerRuntimes, endpoint.Runtime)
			m.clients = append(m.clients, endpoint.Client)
			m.lines[key] = nil
			go m.streamLogs(endpoint.Client, key, name)
			state.containerCount++
		}
	}
}

func sameServer(a, b config.Server) bool {
	return a.Host == b.Host && a.Socket == b.Socket && a.Tag == b.Tag && slices.Equal(a.Containers, b.Containers)
}

func (m *Model) taggedContainerKey(tag, runtimeName, name string) string {
	base := tag + "/" + containerKey(runtimeName, name)
	key := base
	for suffix := 2; slices.Contains(m.containers, key); suffix++ {
		key = fmt.Sprintf("%s#%d", base, suffix)
	}
	return key
}

func (m *Model) fetchContainers() tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		seen := map[*runtime.Client]bool{}
		var containers []containerListItem
		for _, client := range m.clients {
			if client == nil || seen[client] {
				continue
			}
			seen[client] = true
			list, err := client.ListContainers(ctx, true)
			if err != nil {
				return containersListMsg{Err: fmt.Errorf("%s: %w", client.SocketPath, err)}
			}
			for _, c := range list {
				containers = append(containers, containerListItem{Client: client, Container: c})
			}
		}
		return containersListMsg{Containers: containers}
	}
}

func (m *Model) fetchInspect() tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		idx := m.selected
		if idx < 0 || idx >= len(m.clients) || m.clients[idx] == nil {
			return inspectMsg{Err: fmt.Errorf("no client for selected container")}
		}
		info, err := m.clients[idx].InspectContainer(ctx, m.containerName(idx))
		return inspectMsg{Inspect: info, Err: err}
	}
}

func (m *Model) fetchDiff() tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		idx := m.selected
		if idx < 0 || idx >= len(m.clients) || m.clients[idx] == nil {
			return diffMsg{Err: fmt.Errorf("no client for selected container")}
		}
		changes, err := m.clients[idx].DiffContainer(ctx, m.containerName(idx))
		return diffMsg{Changes: changes, Err: err}
	}
}

func (m *Model) fetchTop() tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		idx := m.selected
		if idx < 0 || idx >= len(m.clients) || m.clients[idx] == nil {
			return topMsg{Err: fmt.Errorf("no client for selected container")}
		}
		top, err := m.clients[idx].TopContainer(ctx, m.containerName(idx))
		return topMsg{Top: top, Err: err}
	}
}

func (m *Model) removeServerContainers(srvIdx int) {
	state := &m.serverStates[srvIdx]
	start := state.containerStart
	if start < 0 {
		return
	}
	count := len(m.servers[srvIdx].Containers)
	if state.containerCount > 0 {
		count = state.containerCount
	}
	end := start + count
	if start > len(m.containers) {
		return
	}
	if end > len(m.containers) {
		end = len(m.containers)
	}

	for _, key := range m.containers[start:end] {
		m.streamMu.Lock()
		if cancel, ok := m.streamCancel[key]; ok {
			cancel()
			delete(m.streamCancel, key)
		}
		m.streamMu.Unlock()
		delete(m.lines, key)
		delete(m.stats, key)
		delete(m.disabled, key)
	}

	m.containers = append(m.containers[:start], m.containers[end:]...)
	m.containerNames = append(m.containerNames[:start], m.containerNames[end:]...)
	m.containerRuntimes = append(m.containerRuntimes[:start], m.containerRuntimes[end:]...)
	m.clients = append(m.clients[:start], m.clients[end:]...)

	for i := range m.serverStates {
		if m.serverStates[i].containerStart > start {
			m.serverStates[i].containerStart -= count
		}
	}

	if m.selected >= len(m.containers) {
		m.selected = max(0, len(m.containers)-1)
	}
}

func (m *Model) disconnectServer(srvIdx int) {
	state := &m.serverStates[srvIdx]
	if state.status != "connected" && state.status != "reconnecting" && state.status != "connecting" {
		return
	}
	state.status = ""
	state.err = ""
	for _, session := range state.sessions {
		if session != nil {
			_ = session.Disconnect()
		}
	}
	state.sessions = nil
	m.removeServerContainers(srvIdx)
	state.containerStart = -1
	state.containerCount = 0
}

func (m *Model) disconnectAll() {
	for i := range m.serverStates {
		m.disconnectServer(i)
	}
}
