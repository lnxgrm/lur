package cli

import (
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/lnxgrm/lur/internal/engine"
	"github.com/lnxgrm/lur/internal/execx"
	"github.com/lnxgrm/lur/internal/inspect"
	"github.com/lnxgrm/lur/internal/manifest"
	"github.com/lnxgrm/lur/internal/progress"
	"github.com/lnxgrm/lur/internal/restore"
)

type inspectOptions struct {
	Depth          int
	SubPath        string
	Top            int
	LargestFiles   int
	RepoStats      bool
	ShowPackages   bool
	ShowFlatpak    bool
	ShowExtensions bool
	ShowSystemd    bool
	ShowAll        bool
	Sel            targetSelectFlags
}

func newInspectCmd(runner execx.Runner, opts *rootOptions) *cobra.Command {
	var ioOpts inspectOptions

	cmd := &cobra.Command{
		Use:   "inspect [snapshot]",
		Short: "Inspect snapshot contents, storage breakdown, and physical repository sizes",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if ioOpts.ShowAll {
				ioOpts.ShowPackages = true
				ioOpts.ShowFlatpak = true
				ioOpts.ShowExtensions = true
				ioOpts.ShowSystemd = true
			}

			reqSnap := "latest"
			if len(args) == 1 {
				reqSnap = args[0]
			}

			cleanSubPath := ""
			if strings.TrimSpace(ioOpts.SubPath) != "" {
				validated, err := restore.ValidateSubPaths([]string{ioOpts.SubPath})
				if err != nil {
					return err
				}
				if len(validated) > 0 {
					cleanSubPath = validated[0]
				}
			}

			rt, _, err := resolveRuntimeForCommand(cmd.Context(), runner, opts, ioOpts.Sel, false)
			if err != nil {
				return err
			}
			eng, err := newEngineForRuntime(cmd.Context(), runner, rt)
			if err != nil {
				return err
			}

			prog := progress.NewAuto(cmd.ErrOrStderr(), opts.NoProgress)

			stopMeta := prog.StartSpinner("Loading snapshot and manifest")
			snaps, err := eng.Snapshots(cmd.Context())
			if err != nil {
				stopMeta()
				return err
			}
			snap, err := restore.ResolveSnapshot(snaps, reqSnap)
			if err != nil {
				stopMeta()
				return err
			}
			m, _, _, srcHome, err := restore.LoadSnapshotManifest(cmd.Context(), eng, snap)
			var cryptoInfo engine.RepoCryptoInfo
			var hasCrypto bool
			if err == nil {
				if ci, cErr := eng.CryptoInfo(cmd.Context()); cErr == nil {
					cryptoInfo = ci
					hasCrypto = true
				}
			}
			stopMeta()
			if err != nil {
				return err
			}

			analysisBase := srcHome
			if cleanSubPath != "" {
				analysisBase = filepath.Join(srcHome, cleanSubPath)
			}

			stopTree := prog.StartSpinner("Analyzing snapshot storage usage")
			entries, err := eng.ListFileEntries(cmd.Context(), snap.ID, analysisBase)
			stopTree()
			if err != nil {
				return err
			}
			usage := inspect.AnalyzeUsage(entries, analysisBase, ioOpts.Depth, ioOpts.Top, ioOpts.LargestFiles)

			var snapStats, repoStats engine.RepoStats
			if ioOpts.RepoStats {
				stopStats := prog.StartSpinner("Computing physical repository stats (raw-data)")
				snapStats, err = eng.Stats(cmd.Context(), snap.ID, "raw-data")
				if err == nil {
					repoStats, err = eng.Stats(cmd.Context(), "", "raw-data")
				}
				stopStats()
				if err != nil {
					return err
				}
			}

			out := cmd.OutOrStdout()
			printInspectHeader(out, snap, m, srcHome, cleanSubPath, usage, hasCrypto, cryptoInfo, ioOpts.RepoStats, snapStats, repoStats)
			printUsageBreakdown(out, usage, ioOpts.LargestFiles)
			printManifestSections(out, m, ioOpts)
			return nil
		},
	}

	cmd.Flags().IntVar(&ioOpts.Depth, "depth", 1, "Directory depth for storage breakdown")
	cmd.Flags().StringVar(&ioOpts.SubPath, "path", "", "Relative subpath inside $HOME to analyze")
	cmd.Flags().IntVar(&ioOpts.Top, "top", 15, "Maximum rows in storage breakdown (0 = all)")
	cmd.Flags().IntVar(&ioOpts.LargestFiles, "largest-files", 0, "Show top N largest individual files in the snapshot")
	cmd.Flags().BoolVar(&ioOpts.RepoStats, "repo-stats", false, "Query physical deduplicated/compressed repository stats (restic stats --mode raw-data)")
	cmd.Flags().BoolVar(&ioOpts.ShowPackages, "packages", false, "List all captured user-installed packages")
	cmd.Flags().BoolVar(&ioOpts.ShowFlatpak, "flatpak", false, "List all captured Flatpak remotes and apps")
	cmd.Flags().BoolVar(&ioOpts.ShowExtensions, "extensions", false, "List all captured GNOME Shell extensions")
	cmd.Flags().BoolVar(&ioOpts.ShowSystemd, "systemd", false, "List all captured enabled systemd --user units")
	cmd.Flags().BoolVar(&ioOpts.ShowAll, "all", false, "Show all captured lists (packages, flatpak, extensions, systemd)")
	cmd.Flags().StringVar(&ioOpts.Sel.TargetName, "target", "", "Inspect snapshot from named target in lur.yaml")
	cmd.Flags().StringVar(&ioOpts.Sel.SMBURI, "smb", "", "Inspect snapshot from SMB URI")
	cmd.Flags().StringVar(&ioOpts.Sel.GDrivePath, "gdrive", "", "Inspect snapshot from Google Drive folder path")
	return cmd
}

func printInspectHeader(
	out io.Writer,
	snap engine.Snapshot,
	m *manifest.Manifest,
	srcHome string,
	cleanSubPath string,
	usage inspect.UsageReport,
	hasCrypto bool,
	cryptoInfo engine.RepoCryptoInfo,
	withRepoStats bool,
	snapStats engine.RepoStats,
	repoStats engine.RepoStats,
) {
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
	if hasCrypto {
		fmt.Fprintf(out, "Crypto:   restic repo v%d (%s, %s KDF, %d key(s))\n",
			cryptoInfo.Version, cryptoInfo.Cipher, cryptoInfo.KDF, cryptoInfo.KeyCount)
	}

	if cleanSubPath != "" && snap.Summary != nil {
		added := ""
		if snap.Summary.DataAddedPacked > 0 {
			added = fmt.Sprintf(", added %s packed", progress.FormatBytes(snap.Summary.DataAddedPacked))
		}
		fmt.Fprintf(out, "Size:     %s (%d files%s) | Path %q: %s (%d files)\n",
			progress.FormatBytes(snap.Summary.TotalBytesProcessed),
			snap.Summary.TotalFilesProcessed,
			added,
			cleanSubPath,
			progress.FormatBytes(usage.TotalBytes),
			usage.TotalFiles,
		)
	} else {
		added := ""
		if snap.Summary != nil && snap.Summary.DataAddedPacked > 0 {
			added = fmt.Sprintf(", added %s packed", progress.FormatBytes(snap.Summary.DataAddedPacked))
		}
		fmt.Fprintf(out, "Size:     %s (%d files%s)\n",
			progress.FormatBytes(usage.TotalBytes),
			usage.TotalFiles,
			added,
		)
	}

	if withRepoStats {
		compInfo := ""
		if snapStats.TotalUncompressedSize > 0 {
			compInfo = fmt.Sprintf(", uncompressed %s, ratio %.2fx, saved %.1f%%",
				progress.FormatBytes(snapStats.TotalUncompressedSize),
				snapStats.CompressionRatio,
				snapStats.CompressionSpaceSaving,
			)
		}
		fmt.Fprintf(out, "\nRepository Storage (raw-data):\n")
		fmt.Fprintf(out, "  Snapshot physical: %s%s\n", progress.FormatBytes(snapStats.TotalSize), compInfo)
		fmt.Fprintf(out, "  Total repo size:   %s across %d snapshot(s)\n",
			progress.FormatBytes(repoStats.TotalSize), repoStats.SnapshotsCount)
	}
}

func printUsageBreakdown(out io.Writer, usage inspect.UsageReport, largestN int) {
	fmt.Fprintf(out, "\nStorage Breakdown (depth=%d, base=%s):\n", usage.Depth, usage.BaseDir)
	if len(usage.Buckets) == 0 {
		fmt.Fprintln(out, "  (no files found under base path)")
	} else {
		tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "SIZE\tSHARE\tFILES\tPATH")
		for _, b := range usage.Buckets {
			fmt.Fprintf(tw, "%s\t%.1f%%\t%d\t%s\n",
				progress.FormatBytes(b.Bytes),
				b.Share,
				b.Files,
				b.Path,
			)
		}
		if usage.OtherCount > 0 {
			otherShare := 0.0
			if usage.TotalBytes > 0 {
				otherShare = float64(usage.OtherBytes) * 100.0 / float64(usage.TotalBytes)
			}
			fmt.Fprintf(tw, "%s\t%.1f%%\t%d\t(%d other entries)\n",
				progress.FormatBytes(usage.OtherBytes),
				otherShare,
				usage.OtherFiles,
				usage.OtherCount,
			)
		}
		_ = tw.Flush()
	}

	if largestN > 0 && len(usage.LargestFiles) > 0 {
		fmt.Fprintf(out, "\nLargest Files (top %d):\n", len(usage.LargestFiles))
		tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "SIZE\tPATH")
		for _, f := range usage.LargestFiles {
			fmt.Fprintf(tw, "%s\t%s\n", progress.FormatBytes(f.Size), f.Path)
		}
		_ = tw.Flush()
	}
}

func printManifestSections(out io.Writer, m *manifest.Manifest, ioOpts inspectOptions) {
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
		if ioOpts.ShowPackages && len(m.Packages.UserInstalled) > 0 {
			pkgs := append([]string(nil), m.Packages.UserInstalled...)
			sort.Strings(pkgs)
			for _, p := range pkgs {
				fmt.Fprintf(out, "  - %s\n", p)
			}
		}
	}

	if m.Flatpak != nil {
		fmt.Fprintf(out, "\nFlatpak: %d app(s), %d remote(s)\n", len(m.Flatpak.Apps), len(m.Flatpak.Remotes))
		if ioOpts.ShowFlatpak {
			for _, r := range m.Flatpak.Remotes {
				fmt.Fprintf(out, "  remote: %s (%s) -> %s\n", r.Name, r.Installation, r.URL)
			}
			apps := append([]manifest.FlatpakApp(nil), m.Flatpak.Apps...)
			sort.Slice(apps, func(i, j int) bool { return apps[i].ID < apps[j].ID })
			for _, a := range apps {
				fmt.Fprintf(out, "  - %s (%s, %s)\n", a.ID, emptyFallback(a.Origin, "-"), emptyFallback(a.Installation, "system"))
			}
		}
	}

	if m.Desktop != nil && m.Desktop.GNOME != nil {
		fmt.Fprintf(out, "\nGNOME Extensions: %d enabled, %d user-installed\n",
			len(m.Desktop.GNOME.EnabledExtensions), len(m.Desktop.GNOME.UserExtensions))
		if ioOpts.ShowExtensions {
			enabledSet := make(map[string]bool, len(m.Desktop.GNOME.EnabledExtensions))
			for _, e := range m.Desktop.GNOME.EnabledExtensions {
				enabledSet[e] = true
			}
			seen := make(map[string]bool)
			var allExts []string
			for _, e := range append(append([]string(nil), m.Desktop.GNOME.EnabledExtensions...), m.Desktop.GNOME.UserExtensions...) {
				if !seen[e] {
					seen[e] = true
					allExts = append(allExts, e)
				}
			}
			sort.Strings(allExts)
			for _, e := range allExts {
				state := "disabled"
				if enabledSet[e] {
					state = "enabled"
				}
				fmt.Fprintf(out, "  - %s (%s)\n", e, state)
			}
		}
	}

	if m.SystemdUser != nil {
		fmt.Fprintf(out, "\nSystemd user units: %d enabled\n", len(m.SystemdUser.EnabledUnits))
		if ioOpts.ShowSystemd && len(m.SystemdUser.EnabledUnits) > 0 {
			units := append([]string(nil), m.SystemdUser.EnabledUnits...)
			sort.Strings(units)
			for _, u := range units {
				fmt.Fprintf(out, "  - %s\n", u)
			}
		}
	}
}
