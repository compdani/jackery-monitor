package main

import (
	"fmt"
	"os"
	"os/signal"
	"text/tabwriter"
	"time"
	_ "time/tzdata"

	"github.com/compdani/jackery-monitor/internal/server"
	"github.com/compdani/jackery-monitor/internal/store"
	"github.com/pocketbase/pocketbase"
	"github.com/spf13/cobra"
)

func archiveEnergyCommand(app *pocketbase.PocketBase) *cobra.Command {
	var apply bool
	var device, timezone string
	cmd := &cobra.Command{Use: "archive-energy", Short: "Summarize months older than last month (a dry run unless --apply); never deletes detail", Args: cobra.NoArgs, SilenceUsage: true, RunE: func(cmd *cobra.Command, args []string) error {
		run := server.ArchiveRun{DeviceSN: device, Apply: apply}
		var key []byte
		var err error
		if timezone != "" {
			if run.Loc, err = time.LoadLocation(timezone); err != nil {
				return err
			}
		} else if key, err = store.ReadExistingKey(env("JACKERY_AT_REST_KEY_FILE", app.DataDir()+"/.jackery-creds.key")); err != nil {
			return fmt.Errorf("reading the saved timezone: %w (or pass --timezone)", err)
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
		ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt)
		defer stop()

		w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', tabwriter.AlignRight)
		fmt.Fprintln(w, "device\tmonth\tdays\thours\tsolar kWh\tused kWh\tgrid kWh\treadings\tpack rows\tminutes\tJSON MB\t")
		rows, bytes := 0, int64(0)
		run.Progress = func(m store.ArchivedMonth) {
			d := m.Detail
			fmt.Fprintf(w, "%s\t%s\t%d\t%d\t%.2f\t%.2f\t%.2f\t%d\t%d\t%d\t%.1f\t\n", m.DeviceSN, m.Month, m.Days, m.Hours,
				m.Totals["solar_wh"]/1000, m.Totals["output_wh"]/1000, m.Totals["ac_input_wh"]/1000,
				d["samples"], d["battery_packs"]+d["pack_minutes"], d["energy_minutes"], float64(m.DetailBytes)/1e6)
			for _, n := range d {
				rows += n
			}
			bytes += m.DetailBytes
		}
		s := &server.Server{Store: &store.Store{App: app}, Key: key}
		err = s.ArchiveEnergy(ctx, time.Now(), run)
		w.Flush()
		if err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "\nA later cleanup would delete %d rows holding %.1f MB of readings. Nothing was deleted.\n", rows, float64(bytes)/1e6)
		if !apply {
			fmt.Fprintln(cmd.OutOrStdout(), "Dry run: totals were verified but no summaries were saved.")
		}
		return nil
	}}
	cmd.Flags().BoolVar(&apply, "apply", false, "Save the summaries and switch those months over to them")
	cmd.Flags().StringVar(&device, "device", "", "Only this device serial")
	cmd.Flags().StringVar(&timezone, "timezone", "", "Override the configured timezone, such as America/Chicago")
	return cmd
}
