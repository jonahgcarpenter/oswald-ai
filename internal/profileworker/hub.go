package profileworker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"syscall"

	"github.com/jonahgcarpenter/oswald-ai/internal/tools/governance"
	"github.com/jonahgcarpenter/oswald-ai/internal/workspace/ownership"
)

const WorkerSocketEnv = "OSWALD_WORKER_SOCKET"

// Hub accepts profile worker connections on one private Unix socket. The
// supervisor starts workers under their profile UIDs; the hub maps a
// connection to its profile exclusively through the kernel peer credential,
// never from a profile name supplied over the wire.
type Hub struct {
	root     string
	listener net.Listener
	cancel   context.CancelFunc
	wg       sync.WaitGroup

	mu       sync.Mutex
	clients  map[string]*Client
	changed  map[string]chan struct{}
	profiles map[uint32]string
	env      map[string][]string
}

// StartHub binds the worker socket owned by the orchestrator service identity.
func StartHub(parent context.Context, globalRoot, socketPath string, envPassthrough map[string][]string) (*Hub, error) {
	if parent == nil {
		parent = context.Background()
	}
	reg, err := ownership.LoadRegistry(globalRoot)
	if err != nil {
		return nil, err
	}
	profiles := make(map[uint32]string, len(reg.Profiles))
	for name, id := range reg.Profiles {
		profiles[uint32(id.UID)] = name
	}
	if err := os.MkdirAll(filepath.Dir(socketPath), 0711); err != nil {
		return nil, err
	}
	_ = os.Remove(socketPath)
	listener, err := net.Listen("unix", socketPath)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(socketPath, 0666); err != nil {
		listener.Close()
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	hub := &Hub{
		root: globalRoot, listener: listener, cancel: cancel,
		clients: make(map[string]*Client), changed: make(map[string]chan struct{}), profiles: profiles, env: envPassthrough,
	}
	hub.wg.Add(1)
	go hub.acceptLoop(ctx)
	return hub, nil
}

func (h *Hub) acceptLoop(ctx context.Context) {
	defer h.wg.Done()
	for {
		conn, err := h.listener.Accept()
		if err != nil {
			select {
			case <-ctx.Done():
				return
			default:
				continue
			}
		}
		h.wg.Add(1)
		go func() {
			defer h.wg.Done()
			h.accept(ctx, conn)
		}()
	}
}

func (h *Hub) accept(ctx context.Context, conn net.Conn) {
	unixConn, ok := conn.(*net.UnixConn)
	if !ok {
		conn.Close()
		return
	}
	uid, err := peerUID(unixConn)
	if err != nil {
		conn.Close()
		return
	}
	profile, ok := h.profiles[uid]
	if !ok {
		conn.Close()
		return
	}
	profileRoot := ownership.ProfileRoot(h.root, profile)
	client := &Client{root: profileRoot, parent: ctx}
	client.peer = newRPCPeer(conn, client.handle)
	raw, err := client.peer.call(0, ctx, methodInit, InitRequest{
		Profile: profile, ProfileRoot: profileRoot, ProtocolVersion: protocolVersion, EnvPassthrough: h.env[profile],
	})
	if err != nil {
		client.peer.close()
		return
	}
	var handshake struct {
		Version int `json:"protocol_version"`
	}
	if err := json.Unmarshal(raw, &handshake); err != nil || handshake.Version != protocolVersion {
		client.peer.close()
		return
	}
	h.mu.Lock()
	h.clients[profile] = client
	if waiter := h.changed[profile]; waiter != nil {
		close(waiter)
		delete(h.changed, profile)
	}
	h.mu.Unlock()
	<-client.peer.closed
	h.mu.Lock()
	if h.clients[profile] == client {
		delete(h.clients, profile)
	}
	h.mu.Unlock()
}

func peerUID(conn *net.UnixConn) (uint32, error) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return 0, err
	}
	var ucred *syscall.Ucred
	var sockErr error
	if err := raw.Control(func(fd uintptr) {
		ucred, sockErr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	}); err != nil {
		return 0, err
	}
	if sockErr != nil {
		return 0, sockErr
	}
	return ucred.Uid, nil
}

// Handler forwards one tool to the current worker connection for profile,
// waiting briefly for a restarting worker to reconnect.
func (h *Hub) Handler(profile, tool string) func(context.Context, map[string]interface{}) (governance.Result, error) {
	return func(ctx context.Context, args map[string]interface{}) (governance.Result, error) {
		client, err := h.waitClient(ctx, profile)
		if err != nil {
			return governance.Result{}, err
		}
		return client.Execute(ctx, tool, args)
	}
}

func (h *Hub) waitClient(ctx context.Context, profile string) (*Client, error) {
	for {
		h.mu.Lock()
		client := h.clients[profile]
		waiter := h.changed[profile]
		if client != nil {
			h.mu.Unlock()
			return client, nil
		}
		if waiter == nil {
			waiter = make(chan struct{})
			h.changed[profile] = waiter
		}
		h.mu.Unlock()
		select {
		case <-waiter:
		case <-ctx.Done():
			return nil, fmt.Errorf("profile worker unavailable: %w", ctx.Err())
		}
	}
}

// RunScript forwards one cron script execution to the profile worker.
func (h *Hub) RunScript(ctx context.Context, profile, script string, bound int) (string, error) {
	client, err := h.waitClient(ctx, profile)
	if err != nil {
		return "", err
	}
	return client.RunScript(ctx, script, bound)
}

// Close stops accepting connections and closes all active worker streams.
func (h *Hub) Close() {
	if h == nil {
		return
	}
	h.cancel()
	_ = h.listener.Close()
	h.mu.Lock()
	clients := make([]*Client, 0, len(h.clients))
	for _, client := range h.clients {
		clients = append(clients, client)
	}
	h.mu.Unlock()
	for _, client := range clients {
		client.peer.close()
	}
	h.wg.Wait()
}

// ErrWorkerSocketMissing reports that an active orchestrator was started
// without the supervisor-provided worker socket.
var ErrWorkerSocketMissing = errors.New("profile worker socket is not configured")
