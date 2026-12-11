// Package rpc connects the extension to Hive over stdin and stdout: newline-delimited JSON-RPC 2.0.
//
// It stands in for github.com/githubnext/hive/extensions/sdk, which couldn't be fetched where this was written.
// The method names below are this package's own, not Hive's. Wiring the real SDK means replacing this package
// with calls to the SDK's handlers and its Host (h.PresentIOSurface, h.ClearSurface, …); app.App and the
// renderer don't change. Until then it also makes the program drivable by hand or from a test:
//
//	in (requests or notifications):
//	  initialize, tools/list, tools/call {name, arguments}
//	  view/open {view, key, width, height, scale}   view/close {key}   view/resize {key, width, height, scale}
//	  view/input {key, kind, x, y}                  view/action {key, id, value}   shutdown
//	out (notifications):
//	  surface/present {key, id}   surface/clear {key}   view/update {key, blocks}
//	  workspace/openPane {view, key}                log {message}
package rpc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"

	"github.com/githubnext/hive-extensions/src/shader/internal/app"
	"github.com/githubnext/hive-extensions/src/shader/internal/uniforms"
)

// Version is reported by initialize.
const Version = "0.1.0"

// MaxLine bounds one incoming message (a shader source in tools/call is the large one).
const MaxLine = 1 << 20

// Conn is the connection to Hive. It is the app's Host.
type Conn struct {
	mu  sync.Mutex
	enc *json.Encoder
	err error
}

// NewConn writes to w.
func NewConn(w io.Writer) *Conn { return &Conn{enc: json.NewEncoder(w)} }

type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  any             `json:"params,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (c *Conn) send(m message) {
	m.JSONRPC = "2.0"
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err == nil {
		c.err = c.enc.Encode(m)
	}
}

func (c *Conn) notify(method string, params any) { c.send(message{Method: method, Params: params}) }

// PresentIOSurface tells Hive a new frame is in the global IOSurface id, for the surface block keyed key.
func (c *Conn) PresentIOSurface(key string, id uint32) {
	c.notify("surface/present", map[string]any{"key": key, "id": id})
}

// ClearSurface tells Hive to stop showing key's surface.
func (c *Conn) ClearSurface(key string) { c.notify("surface/clear", map[string]any{"key": key}) }

// UpdateView replaces an open view's blocks.
func (c *Conn) UpdateView(key string, blocks []app.Block) {
	c.notify("view/update", map[string]any{"key": key, "blocks": blocks})
}

// OpenPane asks Hive to open a workspace pane on one of the extension's views.
func (c *Conn) OpenPane(view, key string) error {
	c.notify("workspace/openPane", map[string]any{"view": view, "key": key})
	return nil
}

// Log writes to Hive's log.
func (c *Conn) Log(msg string) { c.notify("log", map[string]any{"message": msg}) }

type viewParams struct {
	View   string  `json:"view"`
	Key    string  `json:"key"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
	Scale  float64 `json:"scale"`
	Kind   string  `json:"kind"`
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	ID     string  `json:"id"`
	Value  any     `json:"value"`
}

// Serve reads requests from r until it ends, ctx is done, or shutdown arrives.
func Serve(ctx context.Context, r io.Reader, c *Conn, a *app.App) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), MaxLine)
	lines := make(chan []byte)
	scanErr := make(chan error, 1)
	go func() {
		defer close(lines)
		for sc.Scan() {
			select {
			case lines <- append([]byte(nil), sc.Bytes()...):
			case <-ctx.Done():
				return
			}
		}
		scanErr <- sc.Err()
	}()
	for {
		select {
		case <-ctx.Done():
			return nil
		case line, ok := <-lines:
			if !ok {
				select {
				case err := <-scanErr:
					return err
				default:
					return nil
				}
			}
			if len(line) == 0 {
				continue
			}
			if stop := handle(c, a, line); stop {
				return nil
			}
		}
	}
}

func handle(c *Conn, a *app.App, line []byte) (stop bool) {
	var in struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	if err := json.Unmarshal(line, &in); err != nil {
		c.send(message{ID: json.RawMessage("null"), Error: &rpcError{-32700, err.Error()}})
		return false
	}
	result, err := dispatch(a, in.Method, in.Params)
	if len(in.ID) == 0 {
		if err != nil {
			c.Log(fmt.Sprintf("%s: %v", in.Method, err))
		}
		return in.Method == "shutdown"
	}
	if err != nil {
		code := -32602
		if errors.Is(err, errNoMethod) {
			code = -32601
		}
		c.send(message{ID: in.ID, Error: &rpcError{code, err.Error()}})
	} else {
		if result == nil {
			result = json.RawMessage("null")
		}
		c.send(message{ID: in.ID, Result: result})
	}
	return in.Method == "shutdown"
}

var errNoMethod = errors.New("no such method")

func dispatch(a *app.App, method string, raw json.RawMessage) (any, error) {
	var p viewParams
	if len(raw) > 0 && method != "tools/call" {
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
	}
	switch method {
	case "initialize":
		return map[string]any{"name": "shader", "version": Version, "tools": app.Tools}, nil
	case "tools/list":
		return map[string]any{"tools": app.Tools}, nil
	case "tools/call":
		var call struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(raw, &call); err != nil {
			return nil, err
		}
		text, err := a.CallTool(call.Name, call.Arguments)
		var te *app.ToolError
		if errors.As(err, &te) {
			return toolResult(te.Msg, true), nil
		}
		if err != nil {
			return nil, err
		}
		return toolResult(text, false), nil
	case "view/open":
		return nil, a.OpenView(p.View, p.Key, p.Width, p.Height, p.Scale)
	case "view/close":
		a.CloseView(p.Key)
		return nil, nil
	case "view/resize":
		a.Resize(p.Key, p.Width, p.Height, p.Scale)
		return nil, nil
	case "view/input":
		a.Input(p.Key, uniforms.Pointer{Kind: p.Kind, X: p.X, Y: p.Y})
		return nil, nil
	case "view/action":
		return nil, a.Action(p.Key, p.ID, p.Value)
	case "shutdown":
		return nil, nil
	}
	return nil, fmt.Errorf("%w: %q", errNoMethod, method)
}

func toolResult(text string, isError bool) map[string]any {
	return map[string]any{"content": []map[string]any{{"type": "text", "text": text}}, "isError": isError}
}
