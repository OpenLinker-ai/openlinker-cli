package shared

import (
	clishared "github.com/OpenLinker-ai/openlinker-cli/pkg/shared"
	"github.com/spf13/cobra"
)

func New(ioStreams clishared.IO, opts *clishared.GlobalOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "shared",
		Short: "List agents shared with you",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, cancel := clishared.ContextForOptions(*opts)
			defer cancel()
			client, err := clishared.UserClient(*opts)
			if err != nil {
				return err
			}
			out, err := client.ListSharedAgents(ctx)
			if err != nil {
				return err
			}
			return clishared.WriteJSON(ioStreams.Stdout, out)
		},
	}
}
