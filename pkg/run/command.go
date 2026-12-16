package runcmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"regexp"
	"strings"
	"syscall"

	"github.com/OpenLinker-ai/openlinker-cli/pkg/shared"
	openlinker "github.com/OpenLinker-ai/openlinker-go"
	"github.com/spf13/cobra"
)

var agentIDPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

func New(ioStreams shared.IO, opts *shared.GlobalOptions) *cobra.Command {
	var (
		agentID        string
		input          string
		inputFile      string
		text           string
		metadata       string
		async          bool
		idempotencyKey string
		conversationID string
		protocolTaskID string
		a2aContext     string
	)
	cmd := &cobra.Command{
		Use:   "run",
		Short: "Run an agent and wait for its result",
		RunE: func(cmd *cobra.Command, args []string) error {
			agentRef := strings.TrimSpace(agentID)
			if agentRef == "" {
				return errors.New("run requires --agent")
			}
			payload, err := shared.Payload(ioStreams.Stdin, input, inputFile, text)
			if err != nil {
				return err
			}
			meta, err := shared.ParseOptionalJSON(metadata)
			if err != nil {
				return shared.MetadataError(err)
			}
			contextValue, conversationSupplied, err := buildA2AContext(a2aContext, cmd.Flags().Changed("a2a-context"), conversationID, protocolTaskID)
			if err != nil {
				return err
			}
			signalCtx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			go func() {
				<-signalCtx.Done()
				stop()
			}()
			defer stop()
			ctx, cancel := context.WithTimeout(signalCtx, opts.Timeout)
			defer cancel()
			client, err := shared.UserClient(*opts)
			if err != nil {
				return err
			}
			resolvedID, err := resolveAgentID(ctx, client, agentRef)
			if err != nil {
				return err
			}
			request := openlinker.RunAgentRequest{
				AgentID:        resolvedID,
				Input:          payload,
				Metadata:       meta,
				IdempotencyKey: strings.TrimSpace(idempotencyKey),
				A2AContext:     contextValue,
			}
			var created *openlinker.RunResponse
			if async {
				created, err = client.StartAgentRun(ctx, request)
			} else {
				created, err = client.RunAgent(ctx, request)
			}
			if err != nil {
				return err
			}
			if !conversationSupplied {
				printConversationHint(ioStreams.Stderr, created)
			}
			if async {
				return shared.WriteJSON(ioStreams.Stdout, created)
			}
			pollClient, err := shared.UserClientWithoutRedirects(*opts)
			if err != nil {
				return err
			}
			final, waitErr := waitForRun(ctx, pollClient, created, opts.Timeout)
			if err := shared.WriteJSON(ioStreams.Stdout, final); err != nil {
				return err
			}
			return waitErr
		},
	}
	cmd.Flags().StringVar(&agentID, "agent", "", "target agent UUID, or slug of a public or unlisted agent")
	cmd.Flags().StringVar(&input, "input", "", "JSON payload or plain text")
	cmd.Flags().StringVar(&inputFile, "input-file", "", "file containing JSON payload or plain text; use - for stdin")
	cmd.Flags().StringVar(&text, "text", "", "plain text input")
	cmd.Flags().StringVar(&metadata, "metadata", "", "JSON metadata")
	cmd.Flags().BoolVar(&async, "async", false, "create the run and return without waiting for terminal state")
	cmd.Flags().StringVar(&idempotencyKey, "idempotency-key", "", "stable run-creation idempotency key")
	cmd.Flags().StringVar(&conversationID, "conversation-id", "", "continue an existing conversation; Core starts a new one when omitted")
	cmd.Flags().StringVar(&protocolTaskID, "protocol-task-id", "", "protocol task ID within the conversation")
	cmd.Flags().StringVar(&a2aContext, "a2a-context", "", "full A2A context JSON object")
	return cmd
}

func buildA2AContext(raw string, rawSupplied bool, conversationID, protocolTaskID string) (*openlinker.RunA2AContext, bool, error) {
	value := &openlinker.RunA2AContext{}
	if trimmed := strings.TrimSpace(raw); rawSupplied || trimmed != "" {
		if !strings.HasPrefix(trimmed, "{") {
			return nil, false, errors.New("--a2a-context must be a JSON object")
		}
		if err := json.Unmarshal([]byte(trimmed), value); err != nil {
			return nil, false, fmt.Errorf("--a2a-context: %w", err)
		}
	}
	value.ProtocolContextID = strings.TrimSpace(value.ProtocolContextID)
	value.RootContextID = strings.TrimSpace(value.RootContextID)
	value.ProtocolTaskID = strings.TrimSpace(value.ProtocolTaskID)
	if conversation := strings.TrimSpace(conversationID); conversation != "" {
		if conflicts(value.ProtocolContextID, conversation) || conflicts(value.RootContextID, conversation) {
			return nil, false, errors.New("--conversation-id conflicts with --a2a-context")
		}
		value.ProtocolContextID = conversation
		value.RootContextID = conversation
	}
	if task := strings.TrimSpace(protocolTaskID); task != "" {
		if conflicts(value.ProtocolTaskID, task) {
			return nil, false, errors.New("--protocol-task-id conflicts with --a2a-context")
		}
		value.ProtocolTaskID = task
	}
	supplied := value.ProtocolContextID != "" || value.RootContextID != ""
	return value, supplied, nil
}

func conflicts(existing, flag string) bool {
	return existing != "" && existing != flag
}

func resolveAgentID(ctx context.Context, client *openlinker.Client, ref string) (string, error) {
	if agentIDPattern.MatchString(ref) {
		return strings.ToLower(ref), nil
	}
	detail, err := client.GetAgent(ctx, ref)
	if err != nil {
		var apiErr *openlinker.Error
		if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound {
			return "", fmt.Errorf("agent %q not found among public or unlisted Agents; private Agents must be called by UUID", ref)
		}
		return "", err
	}
	id := strings.TrimSpace(detail.ID)
	if !agentIDPattern.MatchString(id) {
		return "", fmt.Errorf("agent %q lookup returned no valid id", ref)
	}
	return strings.ToLower(id), nil
}

func printConversationHint(stderr io.Writer, run *openlinker.RunResponse) {
	if run == nil || run.A2AContext == nil {
		return
	}
	id := strings.TrimSpace(run.A2AContext.ProtocolContextID)
	if id == "" {
		return
	}
	fmt.Fprintf(stderr, "conversation: %s (pass --conversation-id %s to continue it)\n", id, id)
}
