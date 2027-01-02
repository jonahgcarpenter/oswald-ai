// Package profileworker runs the OS-effecting profile tools in a persistent
// worker process under the profile's Unix identity. The orchestrator keeps
// model access, policy orchestration, and managed stores; it sends tool calls
// and receives this package's versioned local protocol over an inherited pipe.
package profileworker

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/identity"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/requestctx"
	"github.com/jonahgcarpenter/oswald-ai/internal/providers/llm"
	"github.com/jonahgcarpenter/oswald-ai/internal/tools/governance"
	"github.com/jonahgcarpenter/oswald-ai/internal/transport/media"
)

const protocolVersion = 1

// ScriptRequest runs one cron script inside the profile worker.
type ScriptRequest struct {
	Script string `json:"script"`
	Bound  int    `json:"bound"`
}

// ScriptResponse carries bounded combined output and its exit code.
type ScriptResponse struct {
	Output   string `json:"output"`
	ExitCode int    `json:"exit_code"`
}

// InitRequest is sent once by the orchestrator before tool calls. It contains
// policy names only, never secret values.
type InitRequest struct {
	Profile         string   `json:"profile"`
	ProfileRoot     string   `json:"profile_root"`
	EnvPassthrough  []string `json:"env_passthrough,omitempty"`
	ProtocolVersion int      `json:"protocol_version"`
}

// CallContext carries only request metadata needed to reconstruct the worker's
// tool context. It contains no credentials.
type CallContext struct {
	Principal identity.Principal  `json:"principal"`
	Metadata  requestctx.Metadata `json:"metadata"`
}

// ExecuteRequest invokes one builtin tool in the profile worker.
type ExecuteRequest struct {
	Tool    string                 `json:"tool"`
	Args    map[string]interface{} `json:"args"`
	Context CallContext            `json:"context"`
}

type wireImage struct {
	MimeType          string             `json:"mime_type,omitempty"`
	Data              string             `json:"data"`
	Source            string             `json:"source,omitempty"`
	IsGIFContactSheet bool               `json:"is_gif_contact_sheet,omitempty"`
	Geometry          *llm.ImageGeometry `json:"geometry,omitempty"`
}

type wireResult struct {
	ResultName  string                   `json:"result_name,omitempty"`
	Content     string                   `json:"content,omitempty"`
	Outcome     governance.Outcome       `json:"outcome,omitempty"`
	ReasonCode  string                   `json:"reason_code,omitempty"`
	IsDegraded  bool                     `json:"is_degraded,omitempty"`
	Attachments []media.OutputAttachment `json:"attachments,omitempty"`
	Images      []wireImage              `json:"images,omitempty"`
}

func encodeResult(result governance.Result) wireResult {
	out := wireResult{
		ResultName: result.ResultName, Content: result.Content, Outcome: result.Outcome,
		ReasonCode: result.ReasonCode, IsDegraded: result.IsDegraded, Attachments: result.Attachments,
	}
	for _, image := range result.Images {
		out.Images = append(out.Images, wireImage{
			MimeType: image.MimeType, Data: image.Data, Source: image.Source,
			IsGIFContactSheet: image.IsGIFContactSheet, Geometry: image.Geometry,
		})
	}
	return out
}

func decodeResult(wire wireResult) governance.Result {
	out := governance.Result{
		ResultName: wire.ResultName, Content: wire.Content, Outcome: wire.Outcome,
		ReasonCode: wire.ReasonCode, IsDegraded: wire.IsDegraded, Attachments: wire.Attachments,
	}
	for _, image := range wire.Images {
		out.Images = append(out.Images, llm.InputImage{
			MimeType: image.MimeType, Data: image.Data, Source: image.Source,
			IsGIFContactSheet: image.IsGIFContactSheet, Geometry: image.Geometry,
		})
	}
	return out
}

type wireError struct {
	Code    string `json:"code,omitempty"`
	Message string `json:"message"`
}

func encodeError(err error) *wireError {
	if err == nil {
		return nil
	}
	code := config.ErrorCode(err)
	if code == "unknown_error" {
		code = ""
	}
	return &wireError{Code: code, Message: err.Error()}
}

func decodeError(wire *wireError) error {
	if wire == nil {
		return nil
	}
	if wire.Code != "" {
		return config.NewCodedError(wire.Code, wire.Message)
	}
	return errors.New(wire.Message)
}

type rpcMessage struct {
	ID     uint64          `json:"id"`
	Parent uint64          `json:"parent,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *wireError      `json:"error,omitempty"`
}

type pendingCall struct {
	ch  chan rpcMessage
	ctx context.Context
}

type rpcPeer struct {
	rwc      io.ReadWriteCloser
	dec      *json.Decoder
	enc      *json.Encoder
	writeMu  sync.Mutex
	mu       sync.Mutex
	pending  map[uint64]*pendingCall
	active   map[uint64]context.CancelFunc
	nextID   atomic.Uint64
	closed   chan struct{}
	closeOne sync.Once
	handler  func(ctx context.Context, method string, requestID, parent uint64, params json.RawMessage) (json.RawMessage, error)
}

func newRPCPeer(rwc io.ReadWriteCloser, handler func(context.Context, string, uint64, uint64, json.RawMessage) (json.RawMessage, error)) *rpcPeer {
	peer := &rpcPeer{
		rwc: rwc, dec: json.NewDecoder(bufio.NewReader(rwc)), enc: json.NewEncoder(rwc),
		pending: make(map[uint64]*pendingCall), active: make(map[uint64]context.CancelFunc), closed: make(chan struct{}), handler: handler,
	}
	go peer.readLoop()
	return peer
}

func (p *rpcPeer) readLoop() {
	defer p.closeWithError(errors.New("profile worker connection closed"))
	for {
		var message rpcMessage
		if err := p.dec.Decode(&message); err != nil {
			return
		}
		if message.Method == "" {
			p.resolve(message)
			continue
		}
		if message.Method == "__cancel" {
			var target uint64
			if err := json.Unmarshal(message.Params, &target); err == nil {
				p.cancel(target)
			}
			continue
		}
		if p.handler == nil {
			p.respond(message.ID, nil, config.NewCodedError("profile_worker_no_handler", "profile worker request is unsupported"))
			continue
		}
		go func(message rpcMessage) {
			reqCtx, cancel := context.WithCancel(p.peerContext(message.Parent))
			p.mu.Lock()
			p.active[message.ID] = cancel
			p.mu.Unlock()
			result, err := p.handler(reqCtx, message.Method, message.ID, message.Parent, message.Params)
			p.mu.Lock()
			delete(p.active, message.ID)
			p.mu.Unlock()
			cancel()
			p.respond(message.ID, result, err)
		}(message)
	}
}

func (p *rpcPeer) peerContext(parent uint64) context.Context {
	if parent == 0 {
		return context.Background()
	}
	if parentCtx := p.contextFor(parent); parentCtx != nil {
		return parentCtx
	}
	return context.Background()
}

func (p *rpcPeer) cancel(id uint64) {
	p.mu.Lock()
	cancel := p.active[id]
	p.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (p *rpcPeer) resolve(message rpcMessage) {
	p.mu.Lock()
	call := p.pending[message.ID]
	if call != nil {
		delete(p.pending, message.ID)
	}
	p.mu.Unlock()
	if call != nil {
		call.ch <- message
	}
}

func (p *rpcPeer) contextFor(id uint64) context.Context {
	if id == 0 {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if call := p.pending[id]; call != nil {
		return call.ctx
	}
	return nil
}

func (p *rpcPeer) respond(id uint64, result json.RawMessage, err error) {
	message := rpcMessage{ID: id, Result: result, Error: encodeError(err)}
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	_ = p.enc.Encode(message)
}

func (p *rpcPeer) call(parent uint64, ctx context.Context, method string, params any) (json.RawMessage, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	payload, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	id := p.nextID.Add(1)
	call := &pendingCall{ch: make(chan rpcMessage, 1), ctx: ctx}
	p.mu.Lock()
	select {
	case <-p.closed:
		p.mu.Unlock()
		return nil, errors.New("profile worker connection closed")
	default:
	}
	p.pending[id] = call
	p.mu.Unlock()
	if err := p.write(rpcMessage{ID: id, Parent: parent, Method: method, Params: payload}); err != nil {
		p.forget(id)
		return nil, err
	}
	select {
	case message := <-call.ch:
		if message.Error != nil {
			return nil, decodeError(message.Error)
		}
		return message.Result, nil
	case <-ctx.Done():
		p.forget(id)
		p.sendCancel(id)
		return nil, ctx.Err()
	case <-p.closed:
		p.forget(id)
		return nil, errors.New("profile worker connection closed")
	}
}

func (p *rpcPeer) write(message rpcMessage) error {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	return p.enc.Encode(message)
}

func (p *rpcPeer) sendCancel(id uint64) {
	payload, err := json.Marshal(id)
	if err != nil {
		return
	}
	_ = p.write(rpcMessage{Method: "__cancel", Params: payload})
}

func (p *rpcPeer) forget(id uint64) {
	p.mu.Lock()
	delete(p.pending, id)
	p.mu.Unlock()
}

func (p *rpcPeer) close() {
	p.closeWithError(errors.New("profile worker stopped"))
}

func (p *rpcPeer) closeWithError(err error) {
	p.closeOne.Do(func() {
		close(p.closed)
		_ = p.rwc.Close()
		p.mu.Lock()
		for id, call := range p.pending {
			delete(p.pending, id)
			select {
			case call.ch <- rpcMessage{ID: id, Error: encodeError(err)}:
			default:
			}
		}
		for id, cancel := range p.active {
			delete(p.active, id)
			cancel()
		}
		p.mu.Unlock()
	})
}

func decodeParams(params json.RawMessage, target any) error {
	if len(params) == 0 {
		return fmt.Errorf("profile worker: missing parameters")
	}
	return json.Unmarshal(params, target)
}
