package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/lnxgrm/lur/internal/execx"
	"github.com/lnxgrm/lur/internal/restore"
)

func newInspectCmd(runner execx.Runner, opts *rootOptions) *cobra.Command {
	var sel targetSelectFlags

	cmd := &cobra.Command{
		Use:   "inspect [snapshot]",
		Short: "Inspect the captured system/package manifest stored inside a snapshot",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			reqSnap := "latest"
			if len(args) == 1 {
				reqSnap = args[0]
			}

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
			snap, err := restore.ResolveSnapshot(snaps, reqSnap)
			if err != nil {
				return err
			}

			m, _, _, srcHome, err := restore.LoadSnapshotManifest(cmd.Context(), eng, snap)
			if err != nil {
				return err
			}

			out := cmd.OutOrStdout()
			short := snap.ShortID
			if short == "" && len(snap.ID) >= 8 {
				short = snap.ID[:8]
			}
			tgtName := emptyFallback(m.TargetName, restore.ExtractTagValue(snap, "lur:target="))
			profName := emptyFallback(m.Profile, restore.ExtractTagValue(snap, "lur:profile="))

			fmt.Fprintf(out, "Snapshot: %s (%s)\n", short, snap.Time.Local().Format("2006-01-02 15:04:05"))
			if tgtName != "" || profName != "" {
				fmt.Fprintf(out, "Target:   %s (profile=%s)\n", emptyFallback(tgtName, "-"), emptyFallback(profName, "-"))
			}
			fmt.Fprintf(out, "Host:     %s (%s)\n", m.Hostname, m.Username)
			fmt.Fprintf(out, "Home:     %s\n", srcHome)
			fmt.Fprintf(out, "OS:       %s %s (%s)\n", m.OS.ID, m.OS.VersionID, m.OS.PrettyName)
			fmt.Fprintf(out, "Desktop:  %s\n", emptyFallback(m.DesktopEnv, "none"))

			if m.Packages != nil {
				fmt.Fprintf(out, "\nPackages (%s): %d user-installed\n", m.Packages.Provider, len(m.Packages.UserInstalled))
				if m.Packages.RPMFusion.Free || m.Packages.RPMFusion.NonFree {
					fmt.Fprintf(out, "  RPM Fusion: free=%v nonfree=%v\n", m.Packages.RPMFusion.Free, m.Packages.RPMFusion.NonFree)
				}
				if len(m.Packages.CoprRepos) > 0 {
					fmt.Fprintf(out, "  COPR repos: %s\n", strings.Join(m.Packages.CoprRepos, ", "))
				}
				if len(m.Packages.CustomRepos) > 0 {
					var names []string
					for _, cr := range m.Packages.CustomRepos {
						names = append(names, cr.Filename)
					}
					fmt.Fprintf(out, "  Custom .repo files: %s\n", strings.Join(names, ", "))
				}
			}

			if m.Flatpak != nil {
				fmt.Fprintf(out, "\nFlatpak: %d app(s), %d remote(s)\n", len(m.Flatpak.Apps), len(m.Flatpak.Remotes))
			}
			if m.SystemdUser != nil {
				fmt.Fprintf(out, "\nSystemd user units: %d enabled\n", len(m.SystemdUser.EnabledUnits))
			}
			return nil
		},
	}

	cmd.Flags().StringVar(&sel.TargetName, "target", "", "Inspect snapshot from named target in lur.yaml")
	cmd.Flags().StringVar(&sel.SMBURI, "smb", "", "Inspect snapshot from SMB URI")
	cmd.Flags().StringVar(&sel.GDrivePath, "gdrive", "", "Inspect snapshot from Google Drive folder path")
	return cmd
}
