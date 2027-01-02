package root

import (
	"context"
	"fmt"
	"io"
	"os"

	"github.com/OpenLinker-ai/openlinker-cli/pkg/agents"
	authcmd "github.com/OpenLinker-ai/openlinker-cli/pkg/auth"
	contextcmd "github.com/OpenLinker-ai/openlinker-cli/pkg/context"
	"github.com/OpenLinker-ai/openlinker-cli/pkg/credentials"
	runcmd "github.com/OpenLinker-ai/openlinker-cli/pkg/run"
	"github.com/OpenLinker-ai/openlinker-cli/pkg/runs"
	"github.com/OpenLinker-ai/openlinker-cli/pkg/shared"
	"github.com/OpenLinker-ai/openlinker-cli/pkg/skills"
	"github.com/OpenLinker-ai/openlinker-cli/pkg/tasks"
	"github.com/OpenLinker-ai/openlinker-cli/pkg/workflows"
	"github.com/spf13/cobra"
)

func Run(args []string, stdin io.Reader, stdout, stderr io.Writer, getenv func(string) string) int {
	return RunContext(context.Background(), args, stdin, stdout, stderr, getenv)
}

func RunContext(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer, getenv func(string) string) int {
	if ctx == nil {
		ctx = context.Background()
	}
	if getenv == nil {
		getenv = os.Getenv
	}
	ioStreams := shared.IO{Stdin: stdin, Stdout: stdout, Stderr: stderr, Getenv: getenv}
	opts := shared.DefaultGlobalOptions(getenv)
	cmd := NewCommand(ioStreams, &opts)
	cmd.SetArgs(args)
	if err := cmd.ExecuteContext(ctx); err != nil {
		fmt.Fprintf(stderr, "openlinker: %v\n", err)
		return 1
	}
	return 0
}

func NewCommand(ioStreams shared.IO, opts *shared.GlobalOptions) *cobra.Command {
	if opts == nil {
		defaults := shared.DefaultGlobalOptions(ioStreams.Getenv)
		opts = &defaults
	}

	root := &cobra.Command{
		Use:           "openlinker",
		Short:         "Discover, run, and inspect OpenLinker Agents",
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return cmd.Usage()
		},
	}
	root.SetOut(ioStreams.Stderr)
	root.SetErr(ioStreams.Stderr)
	root.SetUsageFunc(func(cmd *cobra.Command) error {
		printUsage(ioStreams.Stderr)
		return nil
	})
	root.PersistentFlags().StringVar(&opts.APIBase, "api", opts.APIBase, "OpenLinker Core API base URL")
	root.PersistentFlags().StringVar(&opts.UserToken, "token", opts.UserToken, "OpenLinker User Token")
	root.PersistentFlags().DurationVar(&opts.Timeout, "timeout", opts.Timeout, "time limit for API requests, including waiting for a run")

	root.PersistentPreRunE = func(cmd *cobra.Command, args []string) error {
		entry := cmd
		for entry.Parent() != nil && entry.Parent() != root {
			entry = entry.Parent()
		}
		switch entry.Name() {
		case "skills":
			if cmd.Name() == "list" || cmd.Name() == "get" || cmd.Name() == "download" {
				owned, _ := cmd.Flags().GetBool("owned")
				if !owned {
					return nil
				}
			}
		case "agents", "run", "runs", "tasks", "workflows":
		default:
			return nil
		}
		if opts.UserToken != "" || cmd.Flags().Changed("token") {
			return nil
		}
		token, err := credentials.Resolve(opts.APIBase, ioStreams.Getenv)
		if err != nil {
			fmt.Fprintf(ioStreams.Stderr, "Warning: %v; continuing without a saved credential.\n", err)
			return nil
		}
		opts.UserToken = token
		opts.SavedCredential = token != ""
		return nil
	}
	root.AddCommand(authcmd.New(ioStreams, opts))
	root.AddCommand(contextcmd.New(ioStreams, opts))
	root.AddCommand(agents.New(ioStreams, opts))
	root.AddCommand(runcmd.New(ioStreams, opts))
	root.AddCommand(runs.New(ioStreams, opts))
	root.AddCommand(tasks.New(ioStreams, opts))
	root.AddCommand(skills.New(ioStreams, opts))
	root.AddCommand(workflows.New(ioStreams, opts))
	return root
}

func printUsage(stderr io.Writer) {
	fmt.Fprintln(stderr, `Usage:
  openlinker [global flags] auth login [--device-code] [--no-browser] [--credential-store keyring|file]
  openlinker [global flags] auth status
  openlinker [global flags] auth logout
  openlinker [global flags] skills list [--owned] [--query q]
  openlinker [global flags] skills get --id package_id [--version version_id] [--owned]
  openlinker [global flags] skills download --id package_id --version version_id --output new_file [--digest sha256] [--owned]
  openlinker [global flags] skills import --id package_id --version version_id --digest sha256
  openlinker [global flags] skills bindings --agent agent_id
  openlinker [global flags] skills bind --agent agent_id --id private_package_id --version version_id
  openlinker [global flags] skills unbind --agent agent_id --id private_package_id
  openlinker [global flags] context
  openlinker [global flags] agents search [--query q] [--tag tag] [--callable]
  openlinker [global flags] agents shared
  openlinker [global flags] agents get --slug slug
  openlinker [global flags] agents card --slug slug [--extended]
  openlinker [global flags] tasks create --query text [--skill id] [--mcp-tool name]
  openlinker [global flags] run --agent agent_id|slug [--input json|text] [--input-file file] [--text text] [--async] [--idempotency-key key] [--conversation-id id] [--protocol-task-id id] [--a2a-context json]
  openlinker [global flags] runs get --id run_id
  openlinker [global flags] runs children --id run_id
  openlinker [global flags] runs events --id run_id [--limit n]
  openlinker [global flags] runs messages --id run_id
  openlinker [global flags] runs artifacts --id run_id
  openlinker [global flags] runs cancel --id run_id

Global flags:
  --api             OpenLinker Core API base URL, default OPENLINKER_API_BASE, OPENLINKER_URL, or https://openlinker.ai
  --token           OpenLinker User Token, default OPENLINKER_USER_TOKEN
  --timeout         time limit for API requests, including waiting for a run

The CLI always writes JSON to stdout and never prints configured tokens.`)
}
