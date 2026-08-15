package tui

import (
	"context"
	"maps"
	"sync"
	"time"

	"ctrwatch/src/config"
	"ctrwatch/src/runtime"
	"ctrwatch/src/ssh"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
)

const maxLines = 200

type Model struct {
	containers        []string
	containerNames    []string
	containerRuntimes []string
	clients           []*runtime.Client
	lines             map[string][]runtime.LogLine
	stats             map[string]*runtime.ContainerStats
	linesCh           chan []runtime.LogLine
	statsCh           chan map[string]*runtime.ContainerStats
	width             int
	height            int
	selected          int
	focused           bool
	ctx               context.Context
	cancel            context.CancelFunc
	logOpts           runtime.LogOptions
	streamCancel      map[string]context.CancelFunc
	streamMu          sync.Mutex

	view           viewType
	containersInfo []containerListItem
	inspect        *runtime.ContainerInspect
	diff           []runtime.Change
	top            *runtime.TopResponse

	pollInterval time.Duration
	disabled     map[string]bool

	servers      []config.Server
	serverStates []serverState

	logSelectorOpen bool

	setupActive          bool
	setupField           int
	setupInputs          [4]textinput.Model
	setupMessage         string
	setupHosts           []string
	setupEditIdx         int // -1 = add new, >=0 = edit server at this index
	setupHostIdx         int // current SSH alias index for cycling
	detectedSocks        []string
	setupContainerPicker bool
	setupContainerIdx    int
	setupContainerNames  []string
	setupContainerOn     map[string]bool
}

type serverState struct {
	status         string
	sessions       []*ssh.ServerSession
	containerStart int
	containerCount int
	err            string
}

func NewModel(containers []string, clients []*runtime.Client, opts runtime.LogOptions, pollInterval time.Duration, servers ...[]config.Server) *Model {
	ctx, cancel := context.WithCancel(context.Background())
	if pollInterval <= 0 {
		pollInterval = 10 * time.Second
	}
	names := append([]string(nil), containers...)
	normalizedClients := make([]*runtime.Client, len(containers))
	copy(normalizedClients, clients)
	runtimes := make([]string, len(containers))
	for i := range containers {
		if normalizedClients[i] != nil {
			runtimes[i] = normalizedClients[i].Runtime
		}
		if runtimes[i] == "" {
			runtimes[i] = "runtime"
		}
		containers[i] = containerKey(runtimes[i], names[i])
	}
	m := &Model{
		containers:        containers,
		containerNames:    names,
		containerRuntimes: runtimes,
		clients:           normalizedClients,
		lines:             make(map[string][]runtime.LogLine),
		stats:             make(map[string]*runtime.ContainerStats),
		disabled:          make(map[string]bool),
		linesCh:           make(chan []runtime.LogLine, 64),
		statsCh:           make(chan map[string]*runtime.ContainerStats, 4),
		streamCancel:      make(map[string]context.CancelFunc),
		width:             80,
		height:            24,
		ctx:               ctx,
		cancel:            cancel,
		logOpts:           opts,
		pollInterval:      pollInterval,
	}
	if len(servers) > 0 {
		m.servers = servers[0]
		m.serverStates = make([]serverState, len(m.servers))
		for i := range m.serverStates {
			m.serverStates[i].containerStart = -1
		}
	}
	return m
}

func (m *Model) Init() tea.Cmd {
	var cmds []tea.Cmd
	for i, name := range m.containers {
		if i < len(m.clients) && m.clients[i] != nil {
			go m.streamLogs(m.clients[i], name, m.containerName(i))
		}
	}
	for i, s := range m.servers {
		if config.IsLocalHost(s.Host) {
			m.serverStates[i].status = "connecting"
			cmds = append(cmds, m.connectToServer(i))
		}
	}
	go m.pollStats()
	if len(m.servers) > 0 {
		cmds = append(cmds, m.serverStateTick())
	}
	cmds = append(cmds, listenLogs(m.linesCh), listenStats(m.statsCh), textinput.Blink)
	return tea.Batch(cmds...)
}

func (m *Model) containerName(i int) string {
	if i >= 0 && i < len(m.containerNames) {
		return m.containerNames[i]
	}
	if i >= 0 && i < len(m.containers) {
		return m.containers[i]
	}
	return ""
}

func (m *Model) containerRuntime(i int) string {
	if i >= 0 && i < len(m.containerRuntimes) && m.containerRuntimes[i] != "" {
		return m.containerRuntimes[i]
	}
	return "runtime"
}

func containerKey(runtimeName, name string) string {
	if runtimeName == "" {
		runtimeName = "runtime"
	}
	return runtimeName + "/" + name
}

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyMsg:
		return m.updateKey(msg)

	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.resizeInputs()

	case logBatchMsg:
		for _, ll := range msg {
			buf := m.lines[ll.Container]
			buf = append(buf, ll)
			if len(buf) > maxLines {
				buf = buf[len(buf)-maxLines:]
			}
			m.lines[ll.Container] = buf
		}
		return m, listenLogs(m.linesCh)

	case statsMsg:
		maps.Copy(m.stats, msg.Stats)
		return m, listenStats(m.statsCh)

	case containersListMsg:
		if msg.Err != nil {
			m.containersInfo = nil
		} else {
			m.containersInfo = msg.Containers
		}

	case inspectMsg:
		if msg.Err != nil {
			m.inspect = nil
		} else {
			m.inspect = msg.Inspect
		}

	case diffMsg:
		if msg.Err != nil {
			m.diff = nil
		} else {
			m.diff = msg.Changes
		}

	case topMsg:
		if msg.Err != nil {
			m.top = nil
		} else {
			m.top = msg.Top
		}

	case serverStateTickMsg:
		// TODO(wiring): feed the live session state and last error into the view
		// so reconnecting/failed rows stay visible without user interaction.
		if m.view == viewServers && len(m.servers) > 0 {
			return m, m.serverStateTick()
		}

	case discoveredContainersMsg:
		m.applyDiscoveredContainers(msg)

	case serverConnectMsg:
		m.applyServerConnect(msg)
	}

	return m, nil
}
