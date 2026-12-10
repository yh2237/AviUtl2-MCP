package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/yh2237/AviUtl2-MCP/internal/bridge"
	"github.com/yh2237/AviUtl2-MCP/internal/protocol"
)

type diagnoseInput struct {
	Reconnect  bool `json:"reconnect,omitempty" jsonschema:"close and reopen the bridge socket before diagnosing"`
	IncludeLog bool `json:"include_log,omitempty" jsonschema:"include the last fifty bridge calls"`
}

type diagnosticsOutput struct {
	ServerVersion string                     `json:"server_version"`
	Bridge        protocol.DiagnosticsResult `json:"bridge"`
	Context       protocol.Context           `json:"context"`
	ContextError  string                     `json:"context_error,omitempty"`
	LatencyMS     int64                      `json:"latency_ms"`
	Editable      bool                       `json:"editable"`
	Limitations   []string                   `json:"limitations"`
	Log           []bridge.CallLog           `json:"log,omitempty"`
}

func addDiagnosticsTools(server *mcp.Server, client *bridge.Client, version string) {
	addTool(server, &mcp.Tool{Name: "diagnose_connection", Description: "Diagnose the MCP server, native bridge, AviUtl2 host, modules, latency, and SDK limitations. reconnect reopens a stuck socket; include_log adds recent bridge calls."},
		func(ctx context.Context, _ *mcp.CallToolRequest, input diagnoseInput) (*mcp.CallToolResult, diagnosticsOutput, error) {
			started := time.Now()
			if input.Reconnect {
				if _, err := client.Reconnect(ctx); err != nil {
					return nil, diagnosticsOutput{}, fmt.Errorf("reconnect: %w", err)
				}
			}
			bridgeInfo, err := client.Diagnostics(ctx)
			if err != nil {
				return nil, diagnosticsOutput{}, fmt.Errorf("native bridge diagnostics: %w", err)
			}
			output := diagnosticsOutput{ServerVersion: version, Bridge: bridgeInfo, Limitations: limitations(bridgeInfo)}
			if input.IncludeLog {
				output.Log = client.RecentCalls()
			}
			current, err := client.GetContext(ctx)
			if err != nil {
				// プロジェクトを開くまで本体はNO_PROJECTを返す。
				// 診断全体を失敗させず、ブリッジの状態を返す。
				var remote *bridge.RemoteError
				if errors.As(err, &remote) && remote.Code == "NO_PROJECT" {
					output.ContextError = remote.Message
					output.LatencyMS = time.Since(started).Milliseconds()
					output.Limitations = append([]string{"AviUtl2 has no project open yet; wait for startup to finish or create a project, then retry."}, output.Limitations...)
					return nil, output, nil
				}
				return nil, diagnosticsOutput{}, fmt.Errorf("AviUtl2 context: %w", err)
			}
			output.Context = current
			output.LatencyMS = time.Since(started).Milliseconds()
			output.Editable = current.EditState == 0
			return nil, output, nil
		})
}

// MCP側で回避できないSDKの制約と、本体依存の不足を返す。
func limitations(bridgeInfo protocol.DiagnosticsResult) []string {
	values := []string{
		"The AviUtl2 SDK does not expose an Undo command.",
		"Scene setting changes are not Undoable by AviUtl2.",
		"The SDK does not expose a typed track setter; reuse raw values read from AviUtl2.",
		"A cancelled or timed-out call does not stop work already sent to AviUtl2.",
	}
	host := bridgeInfo.HostVersionText
	if host == "" {
		host = "the running AviUtl2"
	}
	capabilities := bridgeInfo.Capabilities
	for _, feature := range []struct {
		name       string
		capability protocol.Capability
	}{
		{"Layer colors", capabilities.LayerColor},
		{"Effect types and flags on placed effects", capabilities.EffectTypeFlags},
		{"Figure and transition name lists", capabilities.FigureTransitionNames},
	} {
		switch {
		case feature.capability.Supported:
		case feature.capability.RequiresVersionText == "":
			// ブリッジがこのcapabilityを知らない。本体ではなくプラグインが古い。
			values = append(values, fmt.Sprintf("%s need a newer AviUtl2 MCP bridge; reinstall the package.", feature.name))
		default:
			values = append(values, fmt.Sprintf("%s need AviUtl2 %s or newer; %s is running.", feature.name, feature.capability.RequiresVersionText, host))
		}
	}
	return values
}
