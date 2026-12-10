package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/yh2237/AviUtl2-MCP/internal/bridge"
	"github.com/yh2237/AviUtl2-MCP/internal/protocol"
)

type bridgeError struct {
	code    string
	message string
}

func (e bridgeError) Error() string { return e.message }

// ループバックで偽ブリッジを立て、ハンドラの戻り値を返す。
func startFakeBridge(t *testing.T, handler func(method string, params json.RawMessage) (any, error)) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				for {
					payload, err := protocol.ReadFrame(conn)
					if err != nil {
						return
					}
					var request protocol.Request
					if err := json.Unmarshal(payload, &request); err != nil {
						return
					}
					response := protocol.Response{ID: request.ID, Version: protocol.Version}
					result, callErr := handler(request.Method, request.Params)
					var coded bridgeError
					switch {
					case errors.As(callErr, &coded):
						response.Error = &protocol.Error{Code: coded.code, Message: coded.message}
					case callErr != nil:
						response.Error = &protocol.Error{Code: "HOST_ERROR", Message: callErr.Error()}
					default:
						if encoded, err := json.Marshal(result); err == nil {
							response.Result = encoded
						}
					}
					encoded, err := json.Marshal(response)
					if err != nil || protocol.WriteFrame(conn, encoded) != nil {
						return
					}
				}
			}()
		}
	}()
	return listener.Addr().String()
}

func connectTestSession(t *testing.T, address string) *mcp.ClientSession {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	server := New(bridge.NewClient(address, 2*time.Second), "test")
	clientTransport, serverTransport := mcp.NewInMemoryTransports()
	go func() { _ = server.Run(ctx, serverTransport) }()
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "test"}, nil).Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func TestToolSurface(t *testing.T) {
	tools, err := connectTestSession(t, "127.0.0.1:1").ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]*mcp.Tool{}
	total := 0
	for _, tool := range tools.Tools {
		names[tool.Name] = tool
		if tool.OutputSchema != nil {
			t.Fatalf("tool %q declares an output schema; results travel as structuredContent so tools/list stays small", tool.Name)
		}
		encoded, err := json.Marshal(tool.InputSchema)
		if err != nil {
			t.Fatalf("tool %q input schema: %v", tool.Name, err)
		}
		total += len(encoded)
	}
	for _, want := range []string{"inspect_scene", "inspect_timeline", "edit_layers", "execute_batch", "set_motion", "add_motion"} {
		if names[want] == nil {
			available := make([]string, 0, len(names))
			for name := range names {
				available = append(available, name)
			}
			sort.Strings(available)
			t.Fatalf("tool %q is missing; registered tools: %v", want, available)
		}
	}
	if len(tools.Tools) < 30 {
		t.Fatalf("only %d tools were registered", len(tools.Tools))
	}
	if total > 64<<10 {
		t.Fatalf("input schemas total %d bytes; keep tools/list below 64 KiB so clients do not spend their context on tool definitions", total)
	}
}

func TestDiagnoseConnectionSurvivesMissingProject(t *testing.T) {
	address := startFakeBridge(t, func(method string, _ json.RawMessage) (any, error) {
		switch method {
		case "diagnostics":
			return protocol.DiagnosticsResult{
				SessionID:           "s",
				HostVersionText:     "2.1.11a",
				RequiredVersionText: "2.1.10",
				Capabilities: protocol.Capabilities{
					LayerColor: protocol.Capability{Supported: false, RequiresVersionText: "2.1.13"},
				},
			}, nil
		case "get_context":
			return nil, bridgeError{code: "NO_PROJECT", message: "AviUtl2 has no project open; create or open a project first"}
		}
		return nil, errors.New("unexpected bridge method " + method)
	})

	session := connectTestSession(t, address)
	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "diagnose_connection", Arguments: map[string]any{}})
	if err != nil {
		t.Fatalf("diagnose_connection: %v", err)
	}
	if result.IsError {
		t.Fatalf("diagnose_connection failed without a project: %v", result.Content)
	}
	encoded, err := json.Marshal(result.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	var output diagnosticsOutput
	if err := json.Unmarshal(encoded, &output); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.ContextError, "no project") {
		t.Fatalf("context_error did not explain the failure: %+v", output)
	}
	if output.Bridge.HostVersionText != "2.1.11a" || output.Bridge.Capabilities.LayerColor.Supported {
		t.Fatalf("bridge capabilities were lost: %+v", output.Bridge)
	}
	found := false
	for _, limitation := range output.Limitations {
		if strings.Contains(limitation, "no project") {
			found = true
		}
	}
	if !found {
		t.Fatalf("limitations did not mention the missing project: %v", output.Limitations)
	}
}

func TestInspectSceneToolRoundTrip(t *testing.T) {
	firstFrame, lastFrame := 0, 59
	address := startFakeBridge(t, func(method string, _ json.RawMessage) (any, error) {
		if method != "inspect_scene" {
			return nil, errors.New("unexpected bridge method " + method)
		}
		return protocol.SceneOverview{
			Context: protocol.Context{SessionID: "s", Generation: 3, SceneID: 0, Width: 1920, Height: 1080, LayerMax: 1},
			Scene:   protocol.SceneTotals{ObjectCount: 2, FirstFrame: &firstFrame, LastFrame: &lastFrame, LayerMax: 1},
			Layers: []protocol.SceneLayerSummary{{
				Index: 0, Name: "Main", Enabled: true, ObjectCount: 2,
				FirstFrame: &firstFrame, LastFrame: &lastFrame, Color: ptr("#112233ff"),
			}},
			Markers: []protocol.Marker{{Frame: 15, Memo: "beat"}},
			BPM:     []protocol.BPMPoint{{Tempo: 120, Beat: 4}},
		}, nil
	})

	session := connectTestSession(t, address)
	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "inspect_scene", Arguments: map[string]any{}})
	if err != nil {
		t.Fatalf("inspect_scene: %v", err)
	}
	encoded, err := json.Marshal(result.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	var overview protocol.SceneOverview
	if err := json.Unmarshal(encoded, &overview); err != nil {
		t.Fatalf("decode structured content: %v", err)
	}
	if overview.Scene.ObjectCount != 2 || len(overview.Layers) != 1 || len(overview.Markers) != 1 || len(overview.BPM) != 1 {
		t.Fatalf("unexpected overview: %+v", overview)
	}
	if overview.Layers[0].Color == nil || *overview.Layers[0].Color != "#112233ff" {
		t.Fatalf("layer color was not preserved: %+v", overview.Layers[0])
	}
	if overview.Context.SessionID != "s" || overview.Context.Generation != 3 {
		t.Fatalf("context was not preserved: %+v", overview.Context)
	}
}

func TestSetLayerColorsPlansOneOperationPerLayer(t *testing.T) {
	address := startFakeBridge(t, func(method string, _ json.RawMessage) (any, error) {
		if method == "get_context" {
			return protocol.Context{SessionID: "s", Generation: 3, SceneID: 0}, nil
		}
		return nil, errors.New("dry_run must not call " + method)
	})

	session := connectTestSession(t, address)
	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "edit_layers",
		Arguments: map[string]any{
			"session_id":  "s",
			"generation":  3,
			"scene_id":    0,
			"operation":   "color",
			"layer_start": 2,
			"layer_end":   4,
			"colors":      []string{"ff0000", "", "default"},
			"dry_run":     true,
		},
	})
	if err != nil {
		t.Fatalf("edit_layers: %v", err)
	}
	encoded, err := json.Marshal(result.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	var plan struct {
		DryRun     bool                      `json:"dry_run"`
		Operations []protocol.BatchOperation `json:"operations"`
		Mutation   *protocol.MutationResult  `json:"mutation"`
	}
	if err := json.Unmarshal(encoded, &plan); err != nil {
		t.Fatalf("decode plan: %v", err)
	}
	if !plan.DryRun || len(plan.Operations) != 3 || plan.Mutation != nil {
		t.Fatalf("unexpected plan: %+v", plan)
	}
	if plan.Operations[0].LayerColor == nil || *plan.Operations[0].LayerColor != "ff0000" {
		t.Fatalf("first layer color was not normalized: %+v", plan.Operations[0])
	}
	for index := 1; index < 3; index++ {
		if plan.Operations[index].LayerColor == nil || *plan.Operations[index].LayerColor != "" {
			t.Fatalf("operation %d should clear the layer color: %+v", index, plan.Operations[index])
		}
	}
	if plan.Operations[2].Layer == nil || *plan.Operations[2].Layer != 4 {
		t.Fatalf("layer range was not applied: %+v", plan.Operations[2])
	}
}

func TestListEffectsOperations(t *testing.T) {
	var oldHost atomic.Bool
	address := startFakeBridge(t, func(method string, _ json.RawMessage) (any, error) {
		switch method {
		case "list_effects":
			return []protocol.EffectDefinition{{Name: "ぼかし", Type: 1, Flags: 1}}, nil
		case "list_figures":
			if oldHost.Load() {
				return nil, bridgeError{code: "UNSUPPORTED_VERSION", message: "figure names requires AviUtl2 2.1.20 or newer, but AviUtl2 reports 2.1.19"}
			}
			return []string{"円", "四角形"}, nil
		case "list_transitions":
			return []string{"クロスフェード"}, nil
		}
		return nil, errors.New("unexpected bridge method " + method)
	})
	session := connectTestSession(t, address)
	call := func(arguments map[string]any) (effectsOutput, *mcp.CallToolResult) {
		t.Helper()
		result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "list_effects", Arguments: arguments})
		if err != nil {
			t.Fatalf("list_effects %v: %v", arguments, err)
		}
		var output effectsOutput
		if !result.IsError {
			encoded, err := json.Marshal(result.StructuredContent)
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(encoded, &output); err != nil {
				t.Fatalf("decode list_effects: %v", err)
			}
		}
		return output, result
	}

	if output, _ := call(map[string]any{}); output.Operation != "effects" || len(output.Effects) != 1 {
		t.Fatalf("default operation should list effects: %+v", output)
	}
	if output, _ := call(map[string]any{"operation": "figures"}); output.Operation != "figures" || len(output.Figures) != 2 || output.Figures[0] != "円" {
		t.Fatalf("figures were not returned: %+v", output)
	}
	if output, _ := call(map[string]any{"operation": "transitions"}); len(output.Transitions) != 1 || output.Effects != nil {
		t.Fatalf("transitions were not returned alone: %+v", output)
	}
	for _, invalid := range []map[string]any{
		{"operation": "figures", "effect": "図形"},
		{"operation": "wipes"},
	} {
		if _, result := call(invalid); !result.IsError {
			t.Fatalf("list_effects accepted %v", invalid)
		}
	}
	oldHost.Store(true)
	_, result := call(map[string]any{"operation": "figures"})
	if encoded, _ := json.Marshal(result.Content); !result.IsError || !strings.Contains(string(encoded), "2.1.20") {
		t.Fatalf("old host error was not surfaced: %s", encoded)
	}
}

func ptr[T any](value T) *T { return &value }
