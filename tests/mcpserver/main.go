// Command mcpserver is an MCP server for the tests, with the official Go SDK. It uses stdio, or Streamable HTTP with
// -http. Over HTTP, it prints its port.
package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type nothing struct{}

type numbers struct {
	A int `json:"a"`
	B int `json:"b"`
}

type message struct {
	Text string `json:"text,omitempty"`
}

type amount struct {
	Size int `json:"size,omitempty"`
}

// add adds a tool to the server. The function returns the parts of the result.
func add[In any](server *mcp.Server, name, description string, run func(context.Context, In) ([]mcp.Content, error)) {
	mcp.AddTool(server, &mcp.Tool{Name: name, Description: description},
		func(ctx context.Context, _ *mcp.CallToolRequest, in In) (*mcp.CallToolResult, any, error) {
			parts, err := run(ctx, in)
			if err != nil {
				return nil, nil, err // The SDK turns this into a result with isError.
			}
			return &mcp.CallToolResult{Content: parts}, nil, nil
		})
}

func text(s string) []mcp.Content { return []mcp.Content{&mcp.TextContent{Text: s}} }

func newServer(pageSize int) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "0.2.0"}, &mcp.ServerOptions{PageSize: pageSize})
	add(server, "add", "Add two numbers", func(_ context.Context, in numbers) ([]mcp.Content, error) {
		return text(fmt.Sprint(in.A + in.B)), nil
	})
	add(server, "env", "The environment variables", func(context.Context, nothing) ([]mcp.Content, error) {
		return text(strings.Join(os.Environ(), "\n") + "\n"), nil
	})
	add(server, "fail", "Always fails, with this text", func(_ context.Context, in message) ([]mcp.Content, error) {
		return nil, errors.New(cmp.Or(in.Text, "no customer 42"))
	})
	add(server, "die", "Ends the server", func(context.Context, nothing) ([]mcp.Content, error) {
		os.Exit(3)
		return nil, nil
	})
	add(server, "hang", "Never answers", func(ctx context.Context, _ nothing) ([]mcp.Content, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	})
	add(server, "image", "One part of each kind", func(context.Context, nothing) ([]mcp.Content, error) {
		return []mcp.Content{
			&mcp.TextContent{Text: "first"},
			&mcp.ImageContent{Data: []byte("unwanted"), MIMEType: "image/png"},
			&mcp.AudioContent{Data: []byte("unwanted"), MIMEType: "audio/wav"},
			&mcp.EmbeddedResource{Resource: &mcp.ResourceContents{URI: "test://text", Text: "second"}},
			&mcp.EmbeddedResource{Resource: &mcp.ResourceContents{URI: "test://blob", Blob: []byte("unwanted")}},
			&mcp.ResourceLink{URI: "test://link", Name: "unwanted"},
		}, nil
	})
	add(server, "large", "A text of this size, or 17 MiB", func(_ context.Context, in amount) ([]mcp.Content, error) {
		return text(strings.Repeat("a", cmp.Or(in.Size, 17<<20))), nil
	})
	var calls atomic.Int32
	add(server, "count", "How often this tool was called", func(context.Context, nothing) ([]mcp.Content, error) {
		return text(fmt.Sprint(calls.Add(1))), nil
	})
	add(server, "child", "Starts a program that runs on", func(context.Context, nothing) ([]mcp.Content, error) {
		// It also inherits descriptor 3, which the tests use to see whether it still runs.
		return text("started"), exec.Command("sleep", "30").Start()
	})
	// Without AddTool of the SDK, because that adds the data as a text too.
	server.AddTool(&mcp.Tool{Name: "data", Description: "Only structured data", InputSchema: map[string]any{"type": "object"}},
		func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{StructuredContent: map[string]any{"customer": 42}}, nil
		})
	server.AddTool(&mcp.Tool{Name: "both", Description: "A part and structured data", InputSchema: map[string]any{"type": "object"}},
		func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{Content: text("a part"), StructuredContent: map[string]any{"customer": 42}}, nil
		})
	return server
}

func main() {
	address := flag.String("http", "", "address for Streamable HTTP, for example 127.0.0.1:0")
	stateless := flag.Bool("stateless", false, "no sessions, as the protocol wants it since 2026-07-28")
	json := flag.Bool("json", false, "answer with application/json instead of text/event-stream")
	token := flag.String("token", "", "the token that each HTTP request needs")
	pageSize := flag.Int("page-size", 0, "how many tools a page of the list has")
	noise := flag.Bool("noise", false, "print log lines to stdout, which is only for the protocol")
	old := flag.String("old", "", "a server without the SDK: plain or flood, see old.go")
	flag.Parse()

	if *noise {
		fmt.Println("INFO starting\n{\"level\": \"info\"}")
	}
	if *old != "" {
		if err := serveOld(*old); err != nil {
			log.Fatal(err)
		}
		return
	}
	server := newServer(*pageSize)
	if *address == "" {
		if err := server.Run(context.Background(), &mcp.StdioTransport{}); err != nil {
			log.Fatal(err)
		}
		return
	}
	listener, err := net.Listen("tcp4", *address)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(listener.Addr().(*net.TCPAddr).Port)
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server },
		&mcp.StreamableHTTPOptions{JSONResponse: *json, Stateless: *stateless})
	log.Fatal(http.Serve(listener, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if *token != "" && r.Header.Get("Authorization") != "Bearer "+*token {
			http.Error(w, "wrong token", http.StatusUnauthorized)
			return
		}
		handler.ServeHTTP(w, r)
	})))
}
