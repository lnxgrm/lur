package cli

import (
	"fmt"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/lnxgrm/lur/internal/execx"
	"github.com/lnxgrm/lur/internal/progress"
	"github.com/lnxgrm/lur/internal/restore"
)

func newListCmd(runner execx.Runner, opts *rootOptions) *cobra.Command {
	var sel targetSelectFlags

	cmd := &cobra.Command{
		Use:   "list",
		Short: "List lur snapshots in the repository",
		RunE: func(cmd *cobra.Command, _ []string) error {
			rt, _, err := resolveRuntimeForCommand(cmd.Context(), runner, opts, sel, false)
			if err != nil {
				return err
			}
			eng, err := newEngineForRuntime(cmd.Context(), runner, rt)
			if err != nil {
				return err
			}
			snaps, err := eng.Snapshots(cmd.Context())
			if err != nil {
				return err
			}
			if len(snaps) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "No lur snapshots found.")
				return nil
			}

			tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "ID\tTIME\tTARGET\tPROFILE\tSIZE\tFILES\tHOST\tUSER\tTAGS")
			for _, s := range snaps {
				id := s.ShortID
				if id == "" && len(s.ID) >= 8 {
					id = s.ID[:8]
				}
				tgt := emptyFallback(restore.ExtractTagValue(s, "lur:target="), "-")
				prof := emptyFallback(restore.ExtractTagValue(s, "lur:profile="), "-")
				sizeCol := "-"
				filesCol := "-"
				if s.Summary != nil {
					sizeCol = progress.FormatBytes(s.Summary.TotalBytesProcessed)
					filesCol = fmt.Sprintf("%d", s.Summary.TotalFilesProcessed)
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
					id,
					s.Time.Local().Format("2006-01-02 15:04:05"),
					tgt,
					prof,
					sizeCol,
					filesCol,
					s.Hostname,
					s.Username,
					strings.Join(s.Tags, ","),
				)
			}
			return tw.Flush()
		},
	}

	cmd.Flags().StringVar(&sel.TargetName, "target", "", "List snapshots from named target in lur.yaml")
	cmd.Flags().StringVar(&sel.SMBURI, "smb", "", "List snapshots from SMB URI")
	cmd.Flags().StringVar(&sel.GDrivePath, "gdrive", "", "List snapshots from Google Drive folder path")
	return cmd
}
