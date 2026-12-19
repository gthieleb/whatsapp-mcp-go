package helpers

import (
	"context"
	"sort"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// groupWriteTools are the tools that must disappear in read-only mode.
var groupWriteTools = []string{"create_group", "update_group", "set_profile_about"}

// listToolNames starts the server on an in-memory transport and asks a client
// for its tool list, which is what a model would see.
func listToolNames(t *testing.T) []string {
	t.Helper()

	ctx := context.Background()
	clientTransport, serverTransport := mcp.NewInMemoryTransports()

	serverSession, err := newMCPServer().Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatalf("connect server: %v", err)
	}
	t.Cleanup(func() { _ = serverSession.Close() })

	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "v0.0.1"}, nil)
	clientSession, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("connect client: %v", err)
	}
	t.Cleanup(func() { _ = clientSession.Close() })

	result, err := clientSession.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("list tools: %v", err)
	}

	names := make([]string, 0, len(result.Tools))
	for _, tool := range result.Tools {
		names = append(names, tool.Name)
	}
	sort.Strings(names)
	return names
}

func containsName(names []string, wanted string) bool {
	for _, name := range names {
		if name == wanted {
			return true
		}
	}
	return false
}

func TestToolListInReadOnlyMode(t *testing.T) {
	t.Setenv("READ_ONLY", "true")

	names := listToolNames(t)

	if !containsName(names, "get_group") {
		t.Errorf("get_group missing in read-only mode, tools: %v", names)
	}
	for _, writeTool := range groupWriteTools {
		if containsName(names, writeTool) {
			t.Errorf("%s registered in read-only mode, tools: %v", writeTool, names)
		}
	}
	for _, sendTool := range []string{"send_message", "send_file", "send_audio_message"} {
		if containsName(names, sendTool) {
			t.Errorf("%s registered in read-only mode, tools: %v", sendTool, names)
		}
	}
}

func TestToolListInWriteMode(t *testing.T) {
	t.Setenv("READ_ONLY", "false")

	names := listToolNames(t)

	for _, writeTool := range groupWriteTools {
		if !containsName(names, writeTool) {
			t.Errorf("%s missing when writes are enabled, tools: %v", writeTool, names)
		}
	}
	if !containsName(names, "get_group") {
		t.Errorf("get_group missing when writes are enabled, tools: %v", names)
	}
	for _, sendTool := range []string{"send_message", "send_file", "send_audio_message"} {
		if !containsName(names, sendTool) {
			t.Errorf("%s missing when writes are enabled, tools: %v", sendTool, names)
		}
	}
}

func TestToolListAlwaysContainsTheReadTools(t *testing.T) {
	t.Setenv("READ_ONLY", "true")

	names := listToolNames(t)

	for _, readTool := range []string{
		"search_contacts",
		"list_messages",
		"get_message_context",
		"list_chats",
		"get_chat",
		"get_direct_chat_by_contact",
		"get_contact_chats",
		"get_last_interaction",
		"download_media",
		"get_login_status",
		"get_pairing_qr",
	} {
		if !containsName(names, readTool) {
			t.Errorf("%s missing in read-only mode, tools: %v", readTool, names)
		}
	}
}
