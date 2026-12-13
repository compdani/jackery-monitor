package main

import (
	"fmt"
	"math"
	"os"
	"os/signal"
	"text/tabwriter"
	"time"

	"github.com/compdani/jackery-monitor/internal/server"
	"github.com/compdani/jackery-monitor/internal/store"
	"github.com/pocketbase/pocketbase"
	"github.com/spf13/cobra"
)

func thinSamplesCommand(app *pocketbase.PocketBase) *cobra.Command {
	var apply, vacuum bool
	var device, timezone string
	var keepDays int
	cmd := &cobra.Command{Use: "thin-samples", Short: "Condense old Siseli and EcoFlow readings to one a minute (a dry run unless --apply)", Args: cobra.NoArgs, SilenceUsage: true, RunE: func(cmd *cobra.Command, args []string) error {
		if vacuum && !apply {
			return fmt.Errorf("--vacuum needs --apply")
		}
		if keepDays < 1 {
			return fmt.Errorf("--keep-days must be at least 1")
		}
		if err := app.Bootstrap(); err != nil {
			return err
		}
		defer app.ResetBootstrapState()
		if apply {
			if err := app.RunAllMigrations(); err != nil {
				return err
			}
		}
		// Days only group the report and the checks, so UTC is a safe fallback.
		loc := time.UTC
		if timezone != "" {
			l, err := time.LoadLocation(timezone)
			if err != nil {
				return err
			}
			loc = l
		} else if key, err := store.ReadExistingKey(env("JACKERY_AT_REST_KEY_FILE", app.DataDir()+"/.jackery-creds.key")); err == nil {
			loc = (&server.Server{Store: &store.Store{App: app}, Key: key}).EnergyLocation()
		}
		ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt)
		defer stop()

		now := time.Now().In(loc)
		until := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc).AddDate(0, 0, -keepDays)
		out := cmd.OutOrStdout()
		fmt.Fprintf(out, "Readings before %s (%s), one a minute.\n\n", until.Format("2006-01-02"), loc)
		w := tabwriter.NewWriter(out, 0, 0, 2, ' ', tabwriter.AlignRight)
		fmt.Fprintln(w, "device\tmonth\tdays\treadings\tkept\tMB\tMB kept\tlargest day change\tdays left alone\t")
		var before, after int
		var bytesBefore, bytesAfter int64
		skipped := 0
		err := (&store.Store{App: app}).ThinSamples(ctx, store.ThinOptions{DeviceSN: device, Until: float64(until.Unix()), Apply: apply, Loc: loc,
			Progress: func(m store.ThinnedMonth) {
				change := "-"
				if m.MaxDiffField != "" {
					change = fmt.Sprintf("%.1f Wh %s", m.MaxDiffWh, m.MaxDiffField)
				}
				left := "0"
				if m.Skipped > 0 {
					left = fmt.Sprintf("%d (up to %.0f Wh)", m.Skipped, math.Ceil(m.SkippedMaxDiffWh))
				}
				fmt.Fprintf(w, "%s\t%s\t%d\t%d\t%d\t%.1f\t%.1f\t%s\t%s\t\n", m.DeviceSN, m.Month, m.Days, m.Before, m.After,
					float64(m.BytesBefore)/1e6, float64(m.BytesAfter)/1e6, change, left)
				before += m.Before
				after += m.After
				bytesBefore += m.BytesBefore
				bytesAfter += m.BytesAfter
				skipped += m.Skipped
			}})
		w.Flush()
		if err != nil {
			return err
		}
		verb := "would remove"
		if apply {
			verb = "removed"
		}
		fmt.Fprintf(out, "\nThinning %s %d of %d readings (%.1f MB of %.1f MB).\n", verb, before-after, before, float64(bytesBefore-bytesAfter)/1e6, float64(bytesBefore)/1e6)
		if skipped > 0 {
			fmt.Fprintf(out, "%d days were left whole because a rebuilt daily total would have moved by more than 20 Wh or 0.5%%.\n", skipped)
		}
		if !apply {
			fmt.Fprintln(out, "Dry run: every day was checked and rolled back. Nothing changed.")
			return nil
		}
		fmt.Fprintln(out, "Stored charts and totals were not touched.")
		if !vacuum {
			fmt.Fprintln(out, "The database file shrinks only after a vacuum (--vacuum, with the server stopped).")
			return nil
		}
		fmt.Fprintln(out, "Vacuuming the database. This can take several minutes…")
		started := time.Now()
		if _, err := app.DB().NewQuery("VACUUM").WithContext(ctx).Execute(); err != nil {
			return fmt.Errorf("vacuum: %w", err)
		}
		fmt.Fprintf(out, "Vacuum finished in %s.\n", time.Since(started).Round(time.Second))
		return nil
	}}
	cmd.Flags().BoolVar(&apply, "apply", false, "Thin the readings")
	cmd.Flags().StringVar(&device, "device", "", "Only this device serial")
	cmd.Flags().StringVar(&timezone, "timezone", "", "Group days in this timezone, such as America/Chicago")
	cmd.Flags().BoolVar(&vacuum, "vacuum", false, "Afterwards, rewrite the database file to release the space (stop the server first; needs free disk about the size of the database)")
	cmd.Flags().IntVar(&keepDays, "keep-days", 1, "Leave this many recent days whole")
	return cmd
}
