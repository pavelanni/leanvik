package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// serveOld is a server with stdio for the protocol of 2025, written by hand because the SDK can't misbehave. It doesn't
// answer requests that it doesn't know, such as server/discover. The modes:
//
//   - plain: only that.
//   - endless-list: each page of the list of tools says that there is one more.
//   - flood: the answer to a call never ends.
func serveOld(mode string) error {
	input := bufio.NewReader(os.Stdin)
	for {
		line, err := input.ReadBytes('\n')
		if err != nil {
			return nil // The agent closed stdin.
		}
		var request struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if err := json.Unmarshal(line, &request); err != nil {
			return err
		}
		var result string
		switch request.Method {
		case "initialize":
			result = `{"protocolVersion": "2025-06-18", "capabilities": {"tools": {}}, "serverInfo": {"name": "old", "version": "1"}}`
		case "tools/list":
			next := ""
			if mode == "endless-list" {
				next = `, "nextCursor": "more"`
			}
			result = `{"tools": [{"name": "add", "description": "Always 5", "inputSchema": {"type": "object"}}]` + next + `}`
		case "tools/call":
			result = `{"content": [{"type": "text", "text": "5"}]}`
			if mode == "flood" {
				fmt.Printf(`{"jsonrpc": "2.0", "id": %s, "result": {"content": [{"type": "text", "text": "`, request.ID)
				for part := strings.Repeat("a", 64<<10); ; {
					if _, err := os.Stdout.WriteString(part); err != nil {
						return err
					}
				}
			}
		default:
			continue
		}
		fmt.Printf("{\"jsonrpc\": \"2.0\", \"id\": %s, \"result\": %s}\n", request.ID, result)
	}
}
