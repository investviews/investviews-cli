package commands

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/investviews/investviews-cli/internal/api"
)

const (
	// defaultReportTimeout outlasts the server, which ends a lost build
	// after 15 minutes.
	defaultReportTimeout = 16 * time.Minute

	// minPollPause is the shortest wait between two polls.
	minPollPause = time.Second
)

// NewReportCmd builds "investviews report".
func NewReportCmd(deps Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "report",
		Short: "The full market report of one area (uses the report limit)",
		Long: `The full InvestViews market report of one area: homes, the last complete
quarter, EUR, in English.

"create" is the only one of these that uses the report limit of the account.
"wait", "list" and "get" are free. For a price, a trend or a comparison use
"investviews stats", not a report.`,
	}
	cmd.AddCommand(newReportCreateCmd(deps), newReportWaitCmd(deps), newReportListCmd(deps), newReportGetCmd(deps))
	return cmd
}

func newReportCreateCmd(deps Deps) *cobra.Command {
	var (
		sel     selectorFlags
		wait    bool
		timeout time.Duration
	)

	cmd := &cobra.Command{
		Use:   "create",
		Short: "Ask for the report of one area (one use of the report limit)",
		Long: `Ask for the market report of one area.

  investviews report create --geo-id R344953
  investviews report create --lat 39.4623 --lng -0.376 --radius-km 5 --wait

⚠️ ONE REPORT IS ONE USE OF THE REPORT LIMIT of the account, which the website
shares. The same request again is free until valid_till, or until a new
quarter starts. A failed report costs nothing.

It needs a token with write access (iv_live_rw_…) and a plan that includes
reports. No plan on sale today has them.

For a price, a trend or a comparison use "investviews stats" instead.

The report is built after the answer. Add --wait, or use "report wait".`,
		Args:         cobra.NoArgs,
		SilenceUsage: true,
	}
	v := addJSONFlag(cmd)
	sel.registerTerritory(cmd)
	cmd.Flags().BoolVar(&wait, "wait", false, "wait until the report is ready, as \"report wait\" does")
	addTimeoutFlag(cmd, &timeout)

	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		client, err := deps.client()
		if err != nil {
			return err
		}
		if cmd.Flags().Changed("timeout") && !wait {
			return &api.ValidationError{Parameter: "timeout", Message: "--timeout is for --wait; add --wait or drop it"}
		}
		params, err := sel.params(cmd, cmd.InOrStdin())
		if err != nil {
			return err
		}
		report, err := client.CreateReport(cmd.Context(), params)
		if err != nil {
			return err
		}
		cost := createCost(report)

		if wait {
			// Said before the wait, so that a timeout or Ctrl-C loses
			// neither the id nor the cost.
			fmt.Fprintf(cmd.ErrOrStderr(), "report %d requested.\n%s\n", report.ID, cost)
			report, _, err = waitForReport(cmd, deps, client, report, timeout)
			return finishReport(cmd, v, report, "", err)
		}

		if report.Status == api.ReportFailed {
			return finishReport(cmd, v, report, cost, nil)
		}
		return emitReport(cmd, v, report.Raw, cost, func(w io.Writer) {
			renderCreated(w, report)
		})
	}
	return cmd
}

func newReportWaitCmd(deps Deps) *cobra.Command {
	var timeout time.Duration

	cmd := &cobra.Command{
		Use:   "wait <id>",
		Short: "Wait until a report is ready (free)",
		Long: `Wait until a report is ready or failed, then show it.

  investviews report wait 12

Exit 0 when it is ready. Exit 1 when it failed, which costs nothing, when
--timeout ends first, or when the API stops answering. The last two say how to
go on: the report is still being built.`,
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
	}
	v := addJSONFlag(cmd)
	addTimeoutFlag(cmd, &timeout)

	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		client, id, err := reportTarget(deps, args[0])
		if err != nil {
			return err
		}
		report, polls, err := waitForReport(cmd, deps, client, &api.Report{
			ReportSummary: api.ReportSummary{ID: id, Status: api.ReportPending},
		}, timeout)
		var cost string
		if polls > 0 {
			cost = costLine(report.Meta, polls, api.EndpointReport)
		}
		return finishReport(cmd, v, report, cost, err)
	}
	return cmd
}

func newReportGetCmd(deps Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "get <id>",
		Short: "Show one report (free)",
		Long: `Show one report of this account.

  investviews report get 12
  investviews report get 12 --json   # the complete report

The text view is short. --json prints the complete report.

Exit 1 when the report failed. A pending report exits 0.`,
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
	}
	v := addJSONFlag(cmd)

	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		client, id, err := reportTarget(deps, args[0])
		if err != nil {
			return err
		}
		report, err := client.Report(cmd.Context(), id)
		if err != nil {
			return err
		}
		return finishReport(cmd, v, report, costLine(report.Meta, 1, api.EndpointReport), nil)
	}
	return cmd
}

func newReportListCmd(deps Deps) *cobra.Command {
	var (
		cursor string
		limit  int
		all    bool
	)

	cmd := &cobra.Command{
		Use:   "list",
		Short: "The reports of this account, newest first (free)",
		Long: `The reports this account has asked for, here or on the website, newest first.

  investviews report list
  investviews report list --limit 10

Reading a report you have is free.`,
		Args:         cobra.NoArgs,
		SilenceUsage: true,
	}
	v := addJSONFlag(cmd)
	cmd.Flags().StringVar(&cursor, "cursor", "", "the previous page's next_cursor, verbatim")
	cmd.Flags().IntVar(&limit, "limit", 0, fmt.Sprintf("reports per page, at most %d (server default %d; --all reads the largest pages)", api.ReportsMaxLimit, api.ReportsDefaultLimit))
	cmd.Flags().BoolVar(&all, "all", false, "read every page, walking the cursor")

	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		client, err := deps.client()
		if err != nil {
			return err
		}
		if all && cursor != "" {
			return &api.ValidationError{Parameter: "cursor", Message: "--all reads from the first page; drop --cursor"}
		}
		list, pages, body, err := readReports(cmd.Context(), client, cursor, limit, all)
		if err != nil {
			return err
		}
		return emitReport(cmd, v, body, costLine(list.Meta, pages, api.EndpointReports), func(w io.Writer) {
			renderReportList(w, list, limit)
		})
	}
	return cmd
}

// readReports reads one page, or with all every page as one list. The body is
// what --json prints: the API's own for one page. Several pages have no single
// body, so theirs is one list that keeps each row as the API sent it.
func readReports(ctx context.Context, client *api.Client, cursor string, limit int, all bool) (*api.ReportList, int, []byte, error) {
	if !all {
		list, err := client.Reports(ctx, cursor, limit)
		if err != nil {
			return nil, 0, nil, err
		}
		return list, 1, list.Raw, nil
	}

	merged := &api.ReportList{}
	var rows []json.RawMessage
	pages := 0
	err := client.ReportsAll(ctx, limit, func(list *api.ReportList) error {
		var page struct {
			Results []json.RawMessage `json:"results"`
		}
		if err := json.Unmarshal(list.Raw, &page); err != nil {
			return fmt.Errorf("cannot read a page of reports: %w", err)
		}
		rows = append(rows, page.Results...)
		merged.Results = append(merged.Results, list.Results...)
		merged.Meta, merged.Raw = list.Meta, list.Raw
		pages++
		return nil
	})
	if err != nil || pages == 1 {
		return merged, pages, merged.Raw, err
	}
	body, err := json.Marshal(map[string]any{"results": rows, "next_cursor": nil})
	return merged, pages, body, err
}

// ─────────────────────────────────────────────────────────────────────────────
// waiting
// ─────────────────────────────────────────────────────────────────────────────

func addTimeoutFlag(cmd *cobra.Command, timeout *time.Duration) {
	cmd.Flags().DurationVar(timeout, "timeout", defaultReportTimeout, "how long to wait for the report")
}

// waitForReport reads the report until it is no longer pending, and returns the
// last answer and the number of reads. A report that is still a bare id (no
// body yet) is read at once; after that each read follows the pause the last
// answer asked for.
func waitForReport(cmd *cobra.Command, deps Deps, client *api.Client, report *api.Report, timeout time.Duration) (*api.Report, int, error) {
	sleep := deps.Sleep
	if sleep == nil {
		sleep = api.SleepContext
	}
	// Ctrl-C ends the wait and not the process, so that --json still prints the
	// last answer.
	interrupted, release := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
	defer release()
	ctx, cancel := context.WithTimeout(interrupted, timeout)
	defer cancel()

	polls := 0
	// stopped says why the wait ended early, and how to go on.
	stopped := func(err error) (*api.Report, int, error) {
		goOn := fmt.Sprintf("To go on: investviews report wait %d", report.ID)
		switch {
		case interrupted.Err() != nil:
			return report, polls, fmt.Errorf("the wait was stopped: %w\n%s", interrupted.Err(), goOn)
		case ctx.Err() != nil && report.Raw == nil:
			return report, polls, fmt.Errorf("could not read report %d in %s: %w\n%s", report.ID, timeout, err, goOn)
		case ctx.Err() != nil:
			return report, polls, fmt.Errorf("report %d is still being built after %s\n%s", report.ID, timeout, goOn)
		}
		if apiErr, ok := api.AsAPIError(err); ok && !apiErr.Retryable() {
			return report, polls, err // a 404 or a bad token: waiting again cannot help
		}
		return report, polls, fmt.Errorf("%w\n%s", err, goOn)
	}

	for report.Status == api.ReportPending {
		if report.Raw != nil {
			if err := sleep(ctx, max(time.Duration(report.PollAfterMs)*time.Millisecond, minPollPause)); err != nil {
				return stopped(err)
			}
		}
		next, err := client.Report(ctx, report.ID)
		if err != nil {
			return stopped(err)
		}
		if polls == 0 && next.Status == api.ReportPending {
			fmt.Fprintf(cmd.ErrOrStderr(), "report %d is being built; waiting up to %s.\n", report.ID, timeout)
		}
		report = next
		polls++
	}
	return report, polls, nil
}

// ─────────────────────────────────────────────────────────────────────────────
// output
// ─────────────────────────────────────────────────────────────────────────────

// emitReport is view.emit for a report answer: --json prints the API's body
// unchanged, and the cost of a report is not a /stats quota line.
func emitReport(cmd *cobra.Command, v *view, body []byte, cost string, text func(io.Writer)) error {
	if v.asJSON {
		if _, err := cmd.OutOrStdout().Write(body); err != nil {
			return err
		}
		if cost != "" {
			fmt.Fprintln(cmd.ErrOrStderr(), cost)
		}
		return nil
	}
	out := cmd.OutOrStdout()
	text(out)
	if cost != "" {
		fmt.Fprintf(out, "\n%s\n", cost)
	}
	return nil
}

// finishReport ends a command that shows one report. waitErr is why a wait
// ended early; the last answer still goes to stdout under --json, so that a
// script keeps the id. A failed report is an error.
func finishReport(cmd *cobra.Command, v *view, report *api.Report, cost string, waitErr error) error {
	if waitErr != nil {
		if v.asJSON && report.Raw != nil {
			if err := emitReport(cmd, v, report.Raw, "", nil); err != nil {
				return err
			}
		}
		return waitErr
	}
	switch report.Status {
	case api.ReportPending, api.ReportReady:
	default:
		if v.asJSON {
			if err := emitReport(cmd, v, report.Raw, cost, nil); err != nil {
				return err
			}
		}
		return endedError(report)
	}

	if v.asJSON {
		return emitReport(cmd, v, report.Raw, cost, nil)
	}
	text := func(w io.Writer) { renderCreated(w, report) }
	if report.Status == api.ReportReady {
		var sections reportView
		if err := json.Unmarshal(report.Report, &sections); err != nil {
			return fmt.Errorf("cannot read the report; use --json to see it: %w", err)
		}
		text = func(w io.Writer) { renderReport(w, report, sections) }
	}
	return emitReport(cmd, v, report.Raw, cost, text)
}

// endedError is the error of a report that is neither pending nor ready.
func endedError(report *api.Report) error {
	if report.Status != api.ReportFailed {
		return fmt.Errorf("report %d has the status %q, which this version does not know", report.ID, report.Status)
	}
	return fmt.Errorf("report %d failed [%s]: %s It cost nothing",
		report.ID, api.DashPtr(report.ErrorCode), api.DashPtr(report.ErrorMessage))
}

// createCost says what "report create" used. The quota headers cannot: the
// report limit is not a request quota.
func createCost(report *api.Report) string {
	switch {
	case report.Meta.Status == 202:
		return "cost: report limit — a new report is one use of it; a failed one is not charged"
	case report.Status == api.ReportFailed:
		return "cost: nothing — a failed report is not charged"
	default:
		// The API answers 200 also when another account made the same report,
		// and that is a use. The answer does not say which.
		return "cost: nothing if you had this report already; otherwise one use of the report limit"
	}
}

// renderCreated shows a report that is not ready yet, or was just asked for.
func renderCreated(w io.Writer, report *api.Report) {
	fmt.Fprintf(w, "report %d — %s (%s, %s)\n", report.ID, report.Status, api.Dash(report.Country), reportPlace(report.ReportSummary))
	next := "wait"
	if report.Status == api.ReportReady {
		next = "get"
	}
	fmt.Fprintf(w, "Next: investviews report %s %d\n", next, report.ID)
}

// reportPlace names the territory as far as a summary does.
func reportPlace(s api.ReportSummary) string {
	switch {
	case s.GeoID != nil:
		return *s.GeoID
	case s.Res != nil:
		return "cells, res " + strconv.Itoa(*s.Res)
	default:
		return "—"
	}
}

// reportView is the part of the sections the text view prints.
type reportView struct {
	Scope struct {
		Label string `json:"label"`
	} `json:"scope"`
	Period struct {
		Label      string `json:"label"`
		RangeLabel string `json:"range_label"`
	} `json:"period"`
	Currency struct {
		Code string `json:"code"`
	} `json:"currency"`
	Benchmark struct {
		Sale benchmarkFigure `json:"sale"`
		Rent benchmarkFigure `json:"rent"`
	} `json:"benchmark"`
	Takeaways map[string]struct {
		Happened string `json:"happened"`
		Matters  string `json:"matters"`
		Advice   string `json:"advice"`
	} `json:"takeaways"`
}

type benchmarkFigure struct {
	Display string `json:"display"`
}

func renderReport(w io.Writer, report *api.Report, view reportView) {
	fmt.Fprintf(w, "report %d — %s (%s)\n", report.ID, api.Dash(view.Scope.Label), api.Dash(report.Country))
	fmt.Fprintf(w, "period %s (%s) · figures in %s\n\n",
		api.Dash(view.Period.Label), api.Dash(view.Period.RangeLabel), api.Dash(view.Currency.Code))
	fmt.Fprintln(w, "Median asking price per m²:")
	fmt.Fprintf(w, "  sale  %s\n", api.Dash(view.Benchmark.Sale.Display))
	fmt.Fprintf(w, "  rent  %s\n", api.Dash(view.Benchmark.Rent.Display))

	names := make([]string, 0, len(view.Takeaways))
	for name := range view.Takeaways {
		names = append(names, name)
	}
	slices.Sort(names)
	if len(names) > 0 {
		fmt.Fprintln(w, "\nTakeaways:")
	}
	for _, name := range names {
		t := view.Takeaways[name]
		fmt.Fprintf(w, "- %s\n", strings.TrimSpace(strings.Join([]string{t.Happened, t.Matters, t.Advice}, " ")))
	}

	fmt.Fprintf(w, "\nThe complete report: investviews report get %d --json > report.json\n", report.ID)
}

func renderReportList(w io.Writer, list *api.ReportList, limit int) {
	if len(list.Results) == 0 {
		fmt.Fprintln(w, "No reports on this page. A report is made with \"investviews report create\" or on the website.")
		return
	}
	table(w, func(tw io.Writer) {
		fmt.Fprintln(tw, "ID\tSTATUS\tCOUNTRY\tPLACE\tCREATED\tVALID UNTIL")
		for _, row := range list.Results {
			fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\t%s\n",
				row.ID, row.Status, api.Dash(row.Country), reportPlace(row), api.Dash(row.CreatedAt), api.DashPtr(row.ValidTill))
		}
	})
	if list.NextCursor != nil {
		next := "investviews report list --cursor " + *list.NextCursor
		if limit > 0 {
			next += " --limit " + strconv.Itoa(limit)
		}
		fmt.Fprintf(w, "\nMore: %s\n", next)
	}
}

// reportTarget is the client and the id of a command that names one report.
func reportTarget(deps Deps, arg string) (*api.Client, int64, error) {
	id, err := strconv.ParseInt(arg, 10, 64)
	if err != nil || id <= 0 {
		return nil, 0, &api.ValidationError{
			Parameter: "id",
			Message:   fmt.Sprintf("%q is not a report id; \"investviews report list\" prints them", arg),
		}
	}
	client, err := deps.client()
	return client, id, err
}
