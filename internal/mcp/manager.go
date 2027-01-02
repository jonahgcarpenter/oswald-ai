package mcp

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/requestctx"
	"github.com/jonahgcarpenter/oswald-ai/internal/tools/governance"
	"github.com/jonahgcarpenter/oswald-ai/internal/workspace/ownership"
	gomcp "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Manager owns scoped MCP client sessions and resolves tools for active users.
type Manager struct {
	store       configurationSource
	resolver    hostnameResolver
	profileRoot string
	sessions    map[string]*server
	generation  uint64
	closed      bool
	mu          sync.Mutex
	log         *config.Logger
}

func newManager(store configurationSource, log *config.Logger) *Manager {
	return &Manager{store: store, sessions: make(map[string]*server), log: log.Server("mcp.manager")}
}

// ServerInfos returns global and user-scoped MCP server metadata visible to userID.
func (m *Manager) ServerInfos(ctx context.Context, userID string) []ServerInfo {
	if m == nil || m.store == nil {
		return nil
	}
	configs, err := m.store.ListForUser(ctx, userID)
	if err != nil {
		m.requestLog(ctx).Warn("mcp.server_configs.list_failed", "failed to list MCP servers", config.F("status", "degraded"), config.ErrorField(err))
		return nil
	}
	infos := make([]ServerInfo, 0, len(configs))
	for _, cfg := range configs {
		info := ServerInfo{Name: cfg.Name, Scope: cfg.Scope, OwnerUserID: cfg.OwnerUserID, Status: serverStatusNotConnected}
		if !cfg.Enabled {
			info.Status = serverStatusDisabled
			infos = append(infos, info)
			continue
		}
		if srv := m.cached(scopeKey(cfg)); srv != nil {
			if srv.reason != "" {
				info.Status = serverStatusError
				info.Reason = srv.reason
			} else {
				info.Status = serverStatusConnected
				info.ToolCount = len(srv.tools)
			}
		}
		infos = append(infos, info)
	}
	sort.Slice(infos, func(i, j int) bool {
		if infos[i].Scope != infos[j].Scope {
			return infos[i].Scope < infos[j].Scope
		}
		return infos[i].Name < infos[j].Name
	})
	return infos
}

// ServerInfo returns a visible server by name for the active user.
func (m *Manager) ServerInfo(ctx context.Context, userID string, name string) (ServerInfo, bool) {
	name = strings.TrimSpace(strings.ToLower(name))
	for _, info := range m.ServerInfos(ctx, userID) {
		if info.Name == name {
			return info, true
		}
	}
	return ServerInfo{}, false
}

// ToolSpecs returns currently connected tools visible to userID.
func (m *Manager) ToolSpecs(ctx context.Context, userID string) []ToolSpec {
	configs, err := m.store.ListForUser(ctx, userID)
	if err != nil {
		m.requestLog(ctx).Warn("mcp.server_configs.list_failed", "failed to list MCP servers", config.F("status", "degraded"), config.ErrorField(err))
		return nil
	}
	var specs []ToolSpec
	for _, cfg := range configs {
		if !cfg.Enabled || isReservedServerName(cfg.Name) {
			continue
		}
		srv, err := m.ensureConnected(ctx, cfg)
		if err != nil {
			continue
		}
		specs = append(specs, srv.tools...)
	}
	return specs
}

// ServerToolSpecs returns tools for a single visible server, connecting lazily.
func (m *Manager) ServerToolSpecs(ctx context.Context, userID, name string) ([]ToolSpec, ServerInfo, error) {
	if isReservedServerName(name) {
		return nil, ServerInfo{}, fmt.Errorf("MCP server name %q is reserved: %w", name, errNameConflict)
	}
	cfg, ok, err := m.resolveConfig(ctx, userID, name)
	if err != nil {
		m.requestLog(ctx).Warn("mcp.server_config.resolve_failed", "failed to resolve MCP server", config.F("status", "degraded"), config.ErrorField(err))
		return nil, ServerInfo{}, err
	}
	if !ok {
		m.requestLog(ctx).Debug("mcp.server_config.not_found", "MCP server is not configured", config.F("status", "rejected"))
		return nil, ServerInfo{}, fmt.Errorf("no configured MCP server named %q: %w", name, errServerUnknown)
	}
	info := ServerInfo{Name: cfg.Name, Scope: cfg.Scope, OwnerUserID: cfg.OwnerUserID, Status: serverStatusNotConnected}
	if !cfg.Enabled {
		info.Status = serverStatusDisabled
		return nil, info, nil
	}
	srv, err := m.ensureConnected(ctx, cfg)
	if err != nil {
		info.Status = serverStatusError
		info.Reason = config.SafeErrorText(err)
		return nil, info, nil
	}
	info.Status = serverStatusConnected
	info.ToolCount = len(srv.tools)
	return append([]ToolSpec(nil), srv.tools...), info, nil
}

// Execute calls a scoped MCP tool visible to userID.
func (m *Manager) Execute(ctx context.Context, userID string, toolName string, args map[string]interface{}) (ExecutionResult, error) {
	serverName, remoteName, ok := splitToolName(toolName)
	if !ok {
		return ExecutionResult{}, fmt.Errorf("invalid MCP tool name %q: %w", toolName, errToolNameInvalid)
	}
	tols, _, err := m.ServerToolSpecs(ctx, userID, serverName)
	if err != nil {
		return ExecutionResult{}, err
	}
	for _, tool := range tols {
		if tool.RemoteName == remoteName || tool.Name == toolName {
			result, err := tool.Handler(ctx, args)
			return ExecutionResult{Result: result, ServerID: tool.ServerID, ServerName: tool.Server, Scope: tool.Scope, OwnerUserID: tool.OwnerUserID, ToolName: tool.Name, RemoteToolName: tool.RemoteName}, err
		}
	}
	return ExecutionResult{}, fmt.Errorf("MCP tool %q is not available: %w", toolName, errToolDown)
}

// Close shuts down connected MCP sessions.
func (m *Manager) Close() error {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
	m.generation++
	var errs []error
	for key, srv := range m.sessions {
		if srv.close != nil {
			if err := m.closeSession(srv.close); err != nil {
				errs = append(errs, fmt.Errorf("close %s MCP session: %w", key, err))
			}
		}
		delete(m.sessions, key)
	}
	return errors.Join(errs...)
}

func (m *Manager) cached(key string) *server {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sessions[key]
}

func (m *Manager) resolveConfig(ctx context.Context, userID, name string) (ServerConfig, bool, error) {
	name = strings.TrimSpace(strings.ToLower(name))
	if cfg, ok, err := m.store.Get(ctx, ScopeGlobal, "", name); err != nil || ok {
		return cfg, ok, err
	}
	if strings.TrimSpace(userID) == "" {
		return ServerConfig{}, false, nil
	}
	return m.store.Get(ctx, ScopeUser, userID, name)
}

func (m *Manager) ensureConnected(ctx context.Context, cfg ServerConfig) (_ *server, err error) {
	key := scopeKey(cfg)
	m.mu.Lock()
	srv := m.sessions[key]
	generation := m.generation
	closed := m.closed
	m.mu.Unlock()
	if closed {
		return nil, errManagerClosed
	}
	if srv != nil && srv.reason == "" {
		return srv, nil
	}
	started := time.Now()
	meta := requestctx.MetadataFromContext(ctx)
	parent := meta.OperationID
	if parent == "" {
		parent = meta.ParentOperationID
	}
	meta.OperationID, meta.ParentOperationID = rand.Text(), parent
	ctx = requestctx.WithMetadata(ctx, meta)
	connectionLog := m.requestLog(ctx).With(config.F("server_id", cfg.ID), config.F("server", cfg.Name), config.F("scope", cfg.Scope))
	phase := "validate"
	defer func() {
		status, outcome := "ok", "ok"
		if err != nil {
			status, outcome = "error", "error"
			if errors.Is(err, context.Canceled) {
				status, outcome = "ok", "canceled"
			}
		}
		fields := []config.Field{config.F("operation", "connect"), config.F("phase", phase), config.F("duration_ms", time.Since(started).Milliseconds()), config.F("status", status), config.F("outcome", outcome)}
		if err != nil {
			fields = append(fields, config.ErrorField(err))
		} else if srv != nil {
			fields = append(fields, config.F("tool_count", len(srv.tools)))
		}
		connectionLog.Debug("mcp.server.connect.complete", "MCP connection completed", fields...)
		if err != nil && !errors.Is(err, context.Canceled) {
			connectFields := []config.Field{config.F("status", "degraded"), config.ErrorField(err)}
			if validateServerName(cfg.Name) == nil {
				connectFields = append(connectFields, config.F("server_name", cfg.Name))
			}
			connectionLog.Warn("mcp.server.connect_failed", "MCP server unavailable", connectFields...)
		}
	}()
	if cfg.Scope == ScopeUser {
		current, ok, err := m.store.Get(ctx, cfg.Scope, cfg.OwnerUserID, cfg.Name)
		if err != nil {
			return nil, err
		}
		if !ok || current.ID != cfg.ID {
			return nil, errOwnerChanged
		}
		cfg = current
	}
	phase = "connect"
	var session *gomcp.ClientSession
	var elicit *elicitationRuntime
	var closeFn func() error
	if strings.TrimSpace(cfg.Command) != "" {
		session, elicit, closeFn, err = connectStdio(ctx, cfg, m.profileRoot)
	} else {
		if _, err := parseAndValidateURL(ctx, cfg.URL, m.resolver); err != nil {
			m.rememberError(key, cfg, generation, err)
			return nil, err
		}
		switch cfg.Transport {
		case TransportStreamableHTTP, "":
			session, elicit, closeFn, err = m.connectStreamableHTTP(ctx, cfg)
		case TransportSSE:
			session, elicit, closeFn, err = connectSSE(ctx, cfg)
		default:
			err = fmt.Errorf("MCP transport %q is not implemented: %w", cfg.Transport, errTransportImpl)
		}
	}
	if err != nil {
		m.rememberError(key, cfg, generation, err)
		return nil, err
	}
	phase = "catalog"
	tools, err := loadToolSpecs(ctx, cfg, session, elicit, m.log)
	if err != nil {
		m.closeSession(closeFn)
		m.rememberError(key, cfg, generation, err)
		return nil, err
	}
	srv = &server{config: cfg, tools: tools, close: closeFn}
	m.mu.Lock()
	if m.closed || m.generation != generation {
		m.mu.Unlock()
		m.closeSession(closeFn)
		return nil, errOwnerChanged
	}
	if old := m.sessions[key]; old != nil && old.close != nil {
		m.closeSession(old.close)
	}
	m.sessions[key] = srv
	m.mu.Unlock()
	return srv, nil
}

func (m *Manager) requestLog(ctx context.Context) *config.Logger {
	return m.log.With(requestctx.LogFields(ctx)...)
}

func (m *Manager) closeSession(closeFn func() error) error {
	started := time.Now()
	err := closeFn()
	fields := []config.Field{config.F("operation_id", rand.Text()), config.F("operation", "close"), config.F("duration_ms", time.Since(started).Milliseconds())}
	if err != nil {
		m.log.Warn("mcp.server.close_failed", "failed to close MCP session", append(fields, config.F("status", "degraded"), config.ErrorField(err))...)
	} else {
		m.log.Debug("mcp.server.close.complete", "closed MCP session", fields...)
	}
	return err
}

func (m *Manager) rememberError(key string, cfg ServerConfig, generation uint64, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || m.generation != generation {
		return
	}
	m.sessions[key] = &server{config: cfg, reason: config.SafeErrorText(err)}
}

func (m *Manager) connectStreamableHTTP(ctx context.Context, cfg ServerConfig) (*gomcp.ClientSession, *elicitationRuntime, func() error, error) {
	httpClient := &http.Client{
		Timeout: 30 * time.Second,
		Transport: &headerTransport{
			base:    http.DefaultTransport,
			headers: cfg.Headers,
		},
	}
	elicit := newElicitationRuntime()
	client := newMCPClient(elicit)
	transport := &gomcp.StreamableClientTransport{Endpoint: cfg.URL, HTTPClient: httpClient, DisableStandaloneSSE: true}
	if cfg.OAuth != nil {
		handler, err := newOAuthRuntime(m.profileRoot, cfg)
		if err != nil {
			return nil, nil, nil, err
		}
		transport.OAuthHandler = handler
	}
	connectCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	session, err := client.Connect(connectCtx, transport, nil)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("connect MCP session: %w", err)
	}
	return session, elicit, session.Close, nil
}

func connectSSE(ctx context.Context, cfg ServerConfig) (*gomcp.ClientSession, *elicitationRuntime, func() error, error) {
	// The SSE hanging GET stream is bound to the Connect context: canceling
	// it terminates the session. Scope the stream to the session lifetime and
	// stop it only on close. Handshake phases are bounded by transport
	// timeouts; http.Client.Timeout would kill the hanging GET. Detaching
	// parent cancellation is intentional: sessions are cached across requests
	// and outlive any single turn. Shutdown closes them via Close.
	streamCtx, stopStream := context.WithCancel(context.WithoutCancel(ctx))
	base := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: 10 * time.Second}).DialContext,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
	}
	httpClient := &http.Client{
		Transport: &headerTransport{
			base:    base,
			headers: cfg.Headers,
		},
	}
	elicit := newElicitationRuntime()
	client := newMCPClient(elicit)
	transport := &gomcp.SSEClientTransport{Endpoint: cfg.URL, HTTPClient: httpClient}
	session, err := client.Connect(streamCtx, transport, nil)
	if err != nil {
		stopStream()
		return nil, nil, nil, fmt.Errorf("connect MCP session: %w", err)
	}
	closeFn := func() error {
		defer stopStream()
		defer base.CloseIdleConnections()
		return session.Close()
	}
	return session, elicit, closeFn, nil
}

func connectStdio(ctx context.Context, cfg ServerConfig, profileRoot string) (*gomcp.ClientSession, *elicitationRuntime, func() error, error) {
	command := strings.TrimSpace(cfg.Command)
	if command == "" {
		return nil, nil, nil, fmt.Errorf("MCP stdio server %q has no command: %w", cfg.Name, errStdioNoCmd)
	}
	stdioArgs := cfg.Args
	// A cached npx package spawns its binary directly instead of keeping an
	// npx parent resident per server; a miss keeps plain npx.
	if launcherBase(command) == "npx" {
		if bin, rest := npxCachedBin(cfg.Args, profileRoot); bin != "" {
			command, stdioArgs = bin, rest
		}
	} else if bin := profileLocalBin(command, profileRoot); bin != "" {
		// A bare command name may be an agent install in the profile's
		// ~/.local/bin; resolve it there before the service process PATH.
		command = bin
	}
	if _, err := exec.LookPath(command); err != nil {
		return nil, nil, nil, fmt.Errorf("MCP stdio server %q needs missing command %q in PATH: %w", cfg.Name, command, err)
	}
	cmd := exec.Command(command, stdioArgs...)
	cmd.SysProcAttr = &syscall.SysProcAttr{}
	if err := ownership.SetProcessCredentialRole(profileRoot, ownership.RoleMCP, cmd.SysProcAttr); err != nil {
		return nil, nil, nil, fmt.Errorf("MCP stdio server credential: %w", err)
	}
	if dir := strings.TrimSpace(cfg.Cwd); dir != "" {
		cmd.Dir = dir
	}
	if len(cfg.Env) > 0 {
		environment := os.Environ()
		for key, value := range cfg.Env {
			environment = append(environment, key+"="+value)
		}
		cmd.Env = environment
	}
	elicit := newElicitationRuntime()
	client := newMCPClient(elicit)
	transport := &gomcp.CommandTransport{Command: cmd, TerminateDuration: 5 * time.Second}
	connectCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	session, err := client.Connect(connectCtx, transport, nil)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("connect MCP session: %w", err)
	}
	return session, elicit, session.Close, nil
}

// toolAllowed reports whether a remote tool passes the operator's
// include/exclude filter. An empty include list allows every tool;
// exclude always wins.
func toolAllowed(include, exclude []string, remote string) bool {
	for _, blocked := range exclude {
		if blocked == remote {
			return false
		}
	}
	if len(include) == 0 {
		return true
	}
	for _, allowed := range include {
		if allowed == remote {
			return true
		}
	}
	return false
}

func loadToolSpecs(ctx context.Context, cfg ServerConfig, session *gomcp.ClientSession, elicit *elicitationRuntime, log *config.Logger) ([]ToolSpec, error) {
	var specs []ToolSpec
	skipped := 0
	defer func() {
		if skipped > 0 && ctx.Err() == nil {
			log.With(requestctx.LogFields(ctx)...).Warn("mcp.tool.skipped", "skipped unsupported MCP catalog entries", config.F("skipped_count", skipped), config.F("status", "degraded"))
		}
	}()
	cursor := ""
	for {
		result, err := session.ListTools(ctx, &gomcp.ListToolsParams{Cursor: cursor})
		if err != nil {
			return nil, fmt.Errorf("list MCP tools: %w", err)
		}
		for _, tool := range result.Tools {
			if tool == nil {
				skipped++
				continue
			}
			if strings.EqualFold(strings.TrimSpace(tool.Name), "tools") {
				skipped++
				continue
			}
			if !toolAllowed(cfg.Include, cfg.Exclude, strings.TrimSpace(tool.Name)) {
				continue
			}
			spec, err := toolSpec(cfg, tool, session, elicit, log)
			if err != nil {
				skipped++
				continue
			}
			specs = append(specs, spec)
		}
		if result.NextCursor == "" {
			break
		}
		cursor = result.NextCursor
	}
	return specs, nil
}

func toolSpec(cfg ServerConfig, tool *gomcp.Tool, session *gomcp.ClientSession, elicit *elicitationRuntime, log *config.Logger) (ToolSpec, error) {
	if elicit == nil {
		elicit = newElicitationRuntime()
	}
	remoteName := strings.TrimSpace(tool.Name)
	if err := validateProviderIdentifier(remoteName); err != nil {
		return ToolSpec{}, fmt.Errorf("invalid remote tool name: %w", err)
	}
	localName := bridgeToolName(cfg.Name, remoteName)
	if err := qualifiedBridgeNameLength(cfg.Name, remoteName); err != nil {
		return ToolSpec{}, err
	}
	params, err := schemaToParams(tool.InputSchema)
	if err != nil {
		return ToolSpec{}, fmt.Errorf("normalize input schema: %w", err)
	}
	description := normalizeCatalogDescription(tool.Description, maxToolDescriptionRuneCount)
	if description == "" {
		description = normalizeCatalogDescription(tool.Title, maxToolDescriptionRuneCount)
	}
	return ToolSpec{Name: localName, Description: description, ServerID: cfg.ID, Server: cfg.Name, Scope: cfg.Scope, OwnerUserID: cfg.OwnerUserID, RemoteName: remoteName, Parameters: params, Handler: func(ctx context.Context, arguments map[string]interface{}) (governance.Result, error) {
		meta := requestctx.MetadataFromContext(ctx)
		principal, _ := requestctx.PrincipalFromContext(ctx)
		reqLog := log.Agent("agent.tool.mcp", meta.RequestID, principal.CanonicalUserID, principal.Gateway, meta.Model).With(requestctx.LogFields(ctx)...)
		reqLog.Debug("agent.tool.mcp.start", "starting MCP tool execution", config.F("tool_name", localName), config.F("remote_tool_name", remoteName), config.F("server", cfg.Name), config.F("scope", cfg.Scope))
		callCtx, call, endCall := elicit.begin(ctx, cfg.Name, remoteName)
		defer endCall()
		result, err := session.CallTool(callCtx, &gomcp.CallToolParams{Name: remoteName, Arguments: arguments})
		if err != nil {
			safe := call.failure()
			if safe == nil {
				safe = safeMCPRequestError(err)
			}
			logMCPRequestFailure(reqLog, err, safe)
			return governance.Result{}, safe
		}
		flattened, err := flattenToolResult(result)
		if err != nil {
			return governance.Result{}, err
		}
		return flattened, nil
	}}, nil
}

func scopeKey(cfg ServerConfig) string {
	if cfg.Scope == ScopeGlobal {
		return ScopeGlobal + ":" + cfg.Name
	}
	return ScopeUser + ":" + cfg.OwnerUserID + ":" + cfg.Name
}
