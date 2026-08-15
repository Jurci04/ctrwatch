package tui

import (
	"context"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"ctrwatch/src/config"
	"ctrwatch/src/runtime"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

func testModel(containers []string) *Model {
	clients := make([]*runtime.Client, len(containers))
	return NewModel(containers, clients, runtime.LogOptions{Tail: "100"}, 0)
}

func TestViewLayoutInvariants(t *testing.T) {
	m := testModel([]string{"api", "worker", "db"})
	m.width = 80
	m.height = 47
	longLine := "\x1b[31m" + strings.Repeat("x", 200) + "\x1b[0m\r"
	for _, name := range m.containers {
		m.lines[name] = []runtime.LogLine{{Container: name, Text: longLine}}
	}
	// Seed stats so log view doesn't show "waiting..."
	for _, name := range m.containers {
		m.stats[name] = &runtime.ContainerStats{Status: "running", CPUPercent: 1.0, MemoryUsage: 1 << 20}
	}

	view := m.View()
	lines := strings.Split(view, "\n")
	if len(lines) != 47 {
		t.Fatalf("view height = %d, want 47", len(lines))
	}
	for _, line := range lines {
		if got := lipgloss.Width(line); got > 78 {
			t.Fatalf("line width = %d, want <= 78: %q", got, line)
		}
	}
}

func TestViewsFitAfterNarrowResize(t *testing.T) {
	m := testModel([]string{"api", "worker", "db", "cache"})
	m.servers = []config.Server{{Tag: "dev", Host: "localhost", Containers: []string{"api"}}}
	m.serverStates = make([]serverState, len(m.servers))
	m.Update(tea.WindowSizeMsg{Width: 32, Height: 12})

	for _, viewType := range []viewType{viewLogs, viewPS, viewStats, viewServers} {
		m.view = viewType
		m.selected = 0
		lines := strings.Split(m.View(), "\n")
		if len(lines) != 12 {
			t.Fatalf("view %d height = %d, want 12", viewType, len(lines))
		}
		for _, line := range lines {
			if width := lipgloss.Width(line); width > 30 {
				t.Fatalf("view %d line width = %d, want <= 30: %q", viewType, width, line)
			}
		}
	}
}

func TestPaginationUsesPerViewRowHeights(t *testing.T) {
	containers := []string{"api", "worker", "db", "cache", "proxy", "queue", "cron", "mail", "search", "metrics"}
	m := testModel(containers)
	m.width = 80
	m.height = 14

	for _, tt := range []struct {
		view viewType
		want int
	}{
		{viewLogs, 2},
		{viewPS, 7},
		{viewStats, 7},
	} {
		m.view = tt.view
		m.logSelectorOpen = false
		if got := m.pageSize(); got != tt.want {
			t.Fatalf("pageSize(%d) = %d, want %d", tt.view, got, tt.want)
		}
	}

	m.view = viewServers
	m.servers = make([]config.Server, len(containers))
	m.serverStates = make([]serverState, len(containers))
	if got := m.pageSize(); got != 6 {
		t.Fatalf("server page size = %d, want 6", got)
	}

	m.view = viewLogs
	m.selected = 0
	m.Update(tea.KeyMsg{Type: tea.KeyPgDown})
	if m.selected != 2 {
		t.Fatalf("log page down selected %d, want 2", m.selected)
	}
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 24})
	if got := m.pageSize(); got != 4 {
		t.Fatalf("resized log page size = %d, want 4", got)
	}
}

func TestVisibleRangeIsPageAligned(t *testing.T) {
	for _, tt := range []struct {
		selected  int
		wantStart int
		wantEnd   int
	}{
		{0, 0, 3},
		{4, 3, 6},
		{9, 9, 10},
	} {
		start, end := visibleRange(10, 3, tt.selected)
		if start != tt.wantStart || end != tt.wantEnd {
			t.Fatalf("visibleRange selected %d = %d:%d, want %d:%d", tt.selected, start, end, tt.wantStart, tt.wantEnd)
		}
	}
}

func TestTUILogHelpers(t *testing.T) {
	if got := cleanLine("\x1b[31mred\x1b[0m\r\tok"); got != "red    ok" {
		t.Fatalf("cleanLine = %q, want %q", got, "red    ok")
	}

	buf := []runtime.LogLine{{Text: "one"}, {Text: "two"}, {Text: ""}, {Text: "\r"}}
	lines := visibleLogLines(buf, 2, 80)
	if len(lines) != 2 || lines[0].text != "one" || lines[1].text != "two" {
		t.Fatalf("visibleLogLines = %#v, want one/two", lines)
	}

	if got := colorLogLine(visibleLogLine{text: "2026 info ok"}); !strings.Contains(got, "\x1b[") {
		t.Fatal("info keyword should be colored")
	}
	if got := colorLogLine(visibleLogLine{text: "plain"}); got != "plain" {
		t.Fatal("plain line should be unchanged")
	}
}

func TestFocusClearsScreenButTabDoesNot(t *testing.T) {
	m := testModel([]string{"api", "worker"})

	model, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = model.(*Model)
	if cmd == nil || cmd() == nil {
		t.Fatal("enter did not request clear screen")
	}

	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyTab})
	if cmd != nil {
		t.Fatal("tab requested clear screen")
	}
}

func TestLogSelectorControlsVisiblePanels(t *testing.T) {
	m := testModel([]string{"api", "worker"})
	m.width = 80
	m.height = 16

	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("m")})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("d")})

	selector := m.viewLogSelector(12, 78)
	if !strings.Contains(selector, "[ ] api") || !strings.Contains(selector, "d toggle") {
		t.Fatalf("selector missing hidden container or help:\n%s", selector)
	}
	if !strings.Contains(m.View(), "m/esc back") {
		t.Fatalf("selector footer missing mode-specific help:\n%s", m.View())
	}
	panels := m.viewLogPanels(12, 78)
	if strings.Contains(panels, "] api") || !strings.Contains(panels, "] worker") {
		t.Fatalf("panels did not exclude hidden container:\n%s", panels)
	}

	m.view = viewPS
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("d")})
	if m.disabled[m.containers[1]] {
		t.Fatal("d changed log visibility outside the logs view")
	}
	if strings.Contains(m.View(), "d hide") {
		t.Fatalf("PS footer advertises a log-only key:\n%s", m.View())
	}
}

func TestLogPanelsAllHiddenMessage(t *testing.T) {
	m := testModel([]string{"api", "worker"})
	m.width = 80
	m.height = 16
	m.disabled[m.containers[0]] = true
	m.disabled[m.containers[1]] = true

	if got := m.viewLogPanels(12, 78); !strings.Contains(got, "all hidden") {
		t.Fatalf("panels missing hidden-state message:\n%s", got)
	}
}

func TestLogSelectorNavigationDiffersFromPanels(t *testing.T) {
	m := testModel([]string{"api", "worker", "db"})
	m.width = 80
	m.height = 16
	m.disabled[m.containers[1]] = true

	m.selected = 0
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	if m.selected != 2 {
		t.Fatalf("panel navigation selected %d, want 2", m.selected)
	}

	m.selected = 0
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("m")})
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	if m.selected != 1 {
		t.Fatalf("selector navigation selected %d, want 1", m.selected)
	}
}

func TestServersViewShowsStatusAndError(t *testing.T) {
	m := testModel([]string{"api", "worker"})
	m.view = viewServers
	m.width = 80
	m.height = 20
	m.selected = 1
	m.servers = []config.Server{
		{Host: "prod", Socket: "/var/run/docker.sock", Containers: []string{"api"}, Tag: "default"},
		{Host: "", Socket: "/run/user/1000/podman/podman.sock", Containers: []string{"worker"}, Tag: "default"},
	}
	m.serverStates = []serverState{
		{status: "connected"},
		{status: "reconnecting", err: "ssh timeout"},
	}

	view := m.View()
	if !strings.Contains(view, "prod") || !strings.Contains(view, "/var/run/docker.sock") {
		t.Fatalf("servers view missing first server:\n%s", view)
	}
	if !strings.Contains(view, "localhost") || !strings.Contains(view, "/run/user/1000/podman") {
		t.Fatalf("servers view missing second server:\n%s", view)
	}
	if !strings.Contains(view, "↻") {
		t.Fatalf("servers view missing reconnecting state:\n%s", view)
	}
	if !strings.Contains(view, "last error: ssh timeout") {
		t.Fatalf("servers view missing last error:\n%s", view)
	}
	tagPos, hostPos := strings.Index(view, "TAG"), strings.Index(view, "HOST")
	if tagPos < 0 || hostPos < 0 || tagPos > hostPos {
		t.Fatalf("tag is not the first table column:\n%s", view)
	}
}

func TestViewSwitching(t *testing.T) {
	m := testModel([]string{"api", "worker"})
	if m.view != viewLogs {
		t.Fatalf("default view = %d, want viewLogs", m.view)
	}

	views := []viewType{viewPS, viewStats, viewServers, viewLogs}
	for _, want := range views {
		m.Update(tea.KeyMsg{Type: tea.KeyRight})
		if m.view != want {
			t.Fatalf("after right = %d, want %d", m.view, want)
		}
	}

	// Left wraps around through all four views.
	leftViews := []viewType{viewServers, viewStats, viewPS, viewLogs}
	for _, want := range leftViews {
		m.Update(tea.KeyMsg{Type: tea.KeyLeft})
		if m.view != want {
			t.Fatalf("after left = %d, want %d", m.view, want)
		}
	}
}

func TestPSViewRendersTable(t *testing.T) {
	m := testModel([]string{"nginx"})
	m.view = viewPS
	m.width = 80
	m.height = 24
	m.containersInfo = []containerListItem{
		{Client: m.clients[0], Container: runtime.Container{ID: "abc123def456", Names: []string{"/nginx"}, Image: "nginx:1.25", State: "running", Status: "Up 2h"}},
	}

	view := m.View()
	if !strings.Contains(view, "nginx") {
		t.Fatalf("ps view missing container name:\n%s", view)
	}
	if !strings.Contains(view, "abc123def456") {
		t.Fatalf("ps view missing container id:\n%s", view)
	}
}

func TestInspectViewRendersMetadata(t *testing.T) {
	m := testModel([]string{"nginx"})
	m.view = viewStats
	m.focused = true
	m.width = 80
	m.height = 24
	m.inspect = &runtime.ContainerInspect{
		ID:    "abc123def456",
		Name:  "/nginx",
		State: runtime.ContainerState{Status: "running"},
		Config: runtime.ContainerConfig{
			Image:  "nginx:1.25",
			Env:    []string{"A=B"},
			Labels: map[string]string{"app": "web"},
		},
	}

	view := m.View()
	if !strings.Contains(view, "nginx") {
		t.Fatalf("inspect view missing name:\n%s", view)
	}
	if !strings.Contains(view, "running") {
		t.Fatalf("inspect view missing status:\n%s", view)
	}
	if !strings.Contains(view, "1 variables") {
		t.Fatalf("inspect view missing env count:\n%s", view)
	}
}

func TestStatsViewRendersStats(t *testing.T) {
	m := testModel([]string{"nginx", "redis"})
	m.view = viewStats
	m.width = 80
	m.height = 24
	m.stats[m.containers[0]] = &runtime.ContainerStats{CPUPercent: 12.5, MemoryUsage: 45 << 20, MemoryLimit: 512 << 20, Status: "running"}
	m.stats[m.containers[1]] = &runtime.ContainerStats{CPUPercent: 2.1, MemoryUsage: 32 << 20, MemoryLimit: 512 << 20, Status: "running"}

	view := m.View()
	if !strings.Contains(view, "nginx") || !strings.Contains(view, "redis") {
		t.Fatalf("stats view missing containers:\n%s", view)
	}
	if !strings.Contains(view, "12.5") {
		t.Fatalf("stats view missing cpu:\n%s", view)
	}
}

func TestStatsViewShowsRuntimeLabels(t *testing.T) {
	docker := runtime.NewClientForSocket("/var/run/docker.sock")
	podman := runtime.NewClientForSocket("/run/user/1000/podman/podman.sock")
	m := NewModel(
		[]string{"api", "api"},
		[]*runtime.Client{docker, podman},
		runtime.LogOptions{},
		0,
	)
	m.view = viewStats
	m.width = 100
	m.height = 24

	view := m.View()
	if !strings.Contains(view, "docker") {
		t.Fatalf("stats view missing docker label:\n%s", view)
	}
	if !strings.Contains(view, "podman") {
		t.Fatalf("stats view missing podman label:\n%s", view)
	}
}

func TestEmptyState(t *testing.T) {
	m := testModel(nil)
	m.width = 80
	m.height = 24

	view := m.View()
	if !strings.Contains(view, "no containers") {
		t.Fatalf("empty state missing message:\n%s", view)
	}
}

func TestEscInFocusedGoesBack(t *testing.T) {
	m := testModel([]string{"api", "worker"})
	m.focused = true

	model, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = model.(*Model)
	if m.focused {
		t.Fatal("esc did not unfocus")
	}
	if cmd == nil || cmd() == nil {
		t.Fatal("esc did not request clear screen")
	}
}

func TestConnectLocalServerUsesConfiguredSocket(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "runtime.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/containers/json" {
			t.Fatalf("path = %q", r.URL.Path)
		}
		_, _ = w.Write([]byte(`[{"Names":["/api"]}]`))
	})}
	go func() { _ = server.Serve(listener) }()
	defer func() { _ = server.Shutdown(context.Background()) }()

	servers := []config.Server{{
		Host:       "localhost",
		Socket:     socket,
		Containers: []string{"api"},
	}}
	m := NewModel(nil, nil, runtime.LogOptions{}, 0, servers)

	msg := m.connectToServer(0)()
	got, ok := msg.(serverConnectMsg)
	if !ok {
		t.Fatalf("msg = %#v", msg)
	}
	if got.err != nil {
		t.Fatal(got.err)
	}
	if len(got.endpoints) != 1 {
		t.Fatalf("endpoints = %#v", got.endpoints)
	}
	if got.endpoints[0].Client.SocketPath != "unix://"+socket {
		t.Fatalf("socket = %q", got.endpoints[0].Client.SocketPath)
	}
}

func TestViewClampsServerSelectionWhenShowingContainers(t *testing.T) {
	m := testModel([]string{"api"})
	m.view = viewStats
	m.selected = 5
	m.width = 80
	m.height = 24

	view := m.View()
	if !strings.Contains(view, "api") {
		t.Fatalf("view missing container:\n%s", view)
	}
	if m.selected != 0 {
		t.Fatalf("selected = %d, want 0", m.selected)
	}
}

func TestViewClearsFocusWhenServerSelectionExceedsContainers(t *testing.T) {
	servers := []config.Server{
		{Host: "one", Containers: []string{"a"}},
		{Host: "two", Containers: []string{"b"}},
		{Host: "three", Containers: []string{"c"}},
	}
	m := NewModel([]string{"api"}, []*runtime.Client{runtime.NewClientForSocket("/var/run/docker.sock")}, runtime.LogOptions{}, 0, servers)
	m.view = viewServers
	m.focused = true
	m.selected = 2
	m.width = 80
	m.height = 24

	view := m.View()
	if !strings.Contains(view, "Servers") {
		t.Fatalf("view missing servers header:\n%s", view)
	}
	if m.focused {
		t.Fatal("focus should be cleared when selected is not a valid container")
	}
}

func TestViewHandlesShortClientSlice(t *testing.T) {
	m := NewModel([]string{"api", "worker"}, nil, runtime.LogOptions{}, 0)
	m.view = viewPS
	m.width = 80
	m.height = 24
	m.containersInfo = []containerListItem{
		{Client: nil, Container: runtime.Container{ID: "abc123def456", Names: []string{"/api"}, Image: "nginx:1.25", State: "running", Status: "Up"}},
	}

	view := m.View()
	if !strings.Contains(view, "api") {
		t.Fatalf("view missing container:\n%s", view)
	}
}

func TestDisconnectServerBoundsContainerSlices(t *testing.T) {
	servers := []config.Server{{
		Host:       "localhost",
		Socket:     "/var/run/docker.sock",
		Containers: []string{"api", "worker"},
	}}
	m := NewModel([]string{"api"}, []*runtime.Client{runtime.NewClientForSocket("/var/run/docker.sock")}, runtime.LogOptions{}, 0, servers)
	m.serverStates[0].status = "connected"
	m.serverStates[0].containerStart = 0

	m.disconnectServer(0)

	if len(m.containers) != 0 {
		t.Fatalf("containers = %#v, want empty", m.containers)
	}
	if len(m.clients) != 0 || len(m.containerNames) != 0 || len(m.containerRuntimes) != 0 {
		t.Fatalf("parallel container slices not trimmed: clients=%d names=%d runtimes=%d", len(m.clients), len(m.containerNames), len(m.containerRuntimes))
	}
}

func TestServerViewCanCreateConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ctrwatch.yaml")
	t.Setenv("CTRWATCH_CONFIG", path)
	m := NewModel(nil, nil, runtime.LogOptions{}, 0)
	m.view = viewServers

	model, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("e")})
	m = model.(*Model)
	if !m.setupActive {
		t.Fatal("setup did not start")
	}
	keys := []tea.KeyMsg{
		{Type: tea.KeyCtrlU},
		{Type: tea.KeyRunes, Runes: []rune("prod")},
		{Type: tea.KeyTab},
		{Type: tea.KeyCtrlU},
		{Type: tea.KeyRunes, Runes: []rune("prod-api")},
		{Type: tea.KeyTab},
		{Type: tea.KeyRunes, Runes: []rune("/run/user/1000/podman/podman.sock")},
		{Type: tea.KeyTab},
		{Type: tea.KeyRunes, Runes: []rune("api, worker")},
		{Type: tea.KeyEnter},
	}
	for _, key := range keys {
		model, _ = m.Update(key)
		m = model.(*Model)
	}

	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	got := cfg.Servers[0]
	if got.Host != "prod-api" || got.Socket != "/run/user/1000/podman/podman.sock" {
		t.Fatalf("server = %+v", got)
	}
	if got.Tag != "prod" {
		t.Fatalf("tag = %q, want prod", got.Tag)
	}
	if !strings.Contains(m.View(), "prod-api") {
		t.Fatalf("view missing server:\n%s", m.View())
	}
}

func TestServerAddRowOpensSetup(t *testing.T) {
	m := NewModel(nil, nil, runtime.LogOptions{}, 0, []config.Server{{Tag: "dev", Containers: []string{"api"}}})
	m.view = viewServers
	m.selected = len(m.servers)
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if !m.setupActive {
		t.Fatal("add server row did not open setup")
	}
}

func TestContainerPickerRemovesMembership(t *testing.T) {
	m := NewModel(nil, nil, runtime.LogOptions{}, 0, []config.Server{{
		Host: "localhost", Containers: []string{"api", "worker"}, Tag: "default",
	}})
	m.startEditSetup(0)
	m.Update(discoveredContainersMsg{names: []string{"api", "worker"}, socket: "/var/run/docker.sock"})
	if !m.setupContainerPicker {
		t.Fatal("container picker did not open")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("d")})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if got := m.setupInputs[3].Value(); got != "worker" {
		t.Fatalf("containers = %q, want worker", got)
	}
}

func TestTaggedContainerKeysKeepDuplicateMembershipsSeparate(t *testing.T) {
	m := testModel(nil)
	m.containers = []string{"shop/docker/api"}
	if got := m.taggedContainerKey("shop", "docker", "api"); got != "shop/docker/api#2" {
		t.Fatalf("key = %q, want shop/docker/api#2", got)
	}
}
