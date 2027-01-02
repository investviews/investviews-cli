package commands

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/investviews/investviews-cli/internal/api"
)

// reportBody is one report as the API sends it. The field order and the
// spacing are not this client's own, so that an unchanged body shows.
func reportBody(status string) string {
	rest := `"error_code":null,"error_message":null,"report":null`
	switch status {
	case "pending":
		rest += `,"poll_after_ms":2000`
	case "failed":
		rest = `"error_code":"generation_failed","error_message":"The report was not produced.","report":null`
	case "ready":
		rest = `"error_code":null,"error_message":null,"report":{"schema_version":3,
 "scope":{"label":"Valencia (city)"},
 "period":{"label":"Q4 2026","range_label":"1 Oct 2026 – 31 Dec 2026"},
 "currency":{"code":"EUR"},
 "benchmark":{"sale":{"display":"€2,000/m²"},"rent":{"display":"€10.0/m²"}},
 "takeaways":{"yield":{"happened":"Rent is 6% of price.","matters":"Costs matter.","advice":"Ask for the costs."}},
 "unknown_section":{"kept":true}}`
	}
	return fmt.Sprintf(`{"status":%q,  "id":12,"country":"es","geo_id":"R1","res":null,
 "created_at":"2027-01-02T10:27:40Z","valid_till":null,"url":"/public/v1/reports/12",%s}`, status, rest)
}

// reportAPI answers each request with the next of answers, and repeats the
// last one.
func reportAPI(answers ...http.HandlerFunc) http.HandlerFunc {
	n := 0
	return func(w http.ResponseWriter, r *http.Request) {
		answer := answers[min(n, len(answers)-1)]
		n++
		answer(w, r)
	}
}

func answers(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		freeHeaders(w)
		writeBody(w, status, body)
	}
}

// pauses records the pauses of a wait and never waits.
type pauses []time.Duration

func (p *pauses) sleep(ctx context.Context, d time.Duration) error {
	*p = append(*p, d)
	return ctx.Err()
}

func methods(res result) []string {
	var out []string
	for _, r := range res.requests {
		out = append(out, r.Method+" "+r.Path)
	}
	return out
}

func mustSucceed(t *testing.T, res result) {
	t.Helper()
	if res.err != nil {
		t.Fatalf("err = %v\n%s", res.err, res.stderr)
	}
}

func mustExit(t *testing.T, res result, code int) {
	t.Helper()
	if res.err == nil || ExitCode(res.err) != code {
		t.Fatalf("err = %v, want exit %d", res.err, code)
	}
}

func TestReportCreateOfANewReport(t *testing.T) {
	var body string
	res := run(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		body = string(b)
		answers(202, reportBody("pending"))(w, r)
	}, "report", "create", "--geo-id", "R1")

	mustSucceed(t, res)
	if body != `{"geo_id":"R1"}` {
		t.Errorf("body = %s", body)
	}
	contains(t, res.stdout, "report 12 — pending (es, R1)")
	contains(t, res.stdout, "Next: investviews report wait 12")
	contains(t, res.stdout, "one use of it")
}

// Another account can have made the same report: then a 200 is a use too.
func TestReportCreateOfAnExistingReportDoesNotPromiseThatItWasFree(t *testing.T) {
	res := run(t, answers(200, reportBody("ready")), "report", "create", "--geo-id", "R1")
	mustSucceed(t, res)
	contains(t, res.stdout, "Next: investviews report get 12")
	contains(t, res.stdout, "cost: nothing if you had this report already; otherwise one use")
}

func TestReportCreateThatFailedAtOnce(t *testing.T) {
	res := run(t, answers(200, reportBody("failed")), "report", "create", "--geo-id", "R1")
	mustExit(t, res, api.ExitError)
	contains(t, res.err.Error(), "generation_failed")
	contains(t, res.err.Error(), "cost nothing")
}

func TestReportCreateRefusesSelectorsLocally(t *testing.T) {
	for name, args := range map[string][]string{
		"none":                 {},
		"two":                  {"--geo-id", "R1", "--lat", "1", "--lng", "2", "--radius-km", "3"},
		"half a circle":        {"--lat", "1", "--lng", "2"},
		"res with a place":     {"--geo-id", "R1", "--res", "8"},
		"words instead of ids": {"--h3", "cells"},
	} {
		t.Run(name, func(t *testing.T) {
			res := run(t, nil, append([]string{"report", "create"}, args...)...)
			mustExit(t, res, api.ExitError)
			if res.hits() != 0 {
				t.Errorf("sent %d requests, want 0", res.hits())
			}
		})
	}
}

func TestReportCreateTakesNoFilters(t *testing.T) {
	res := run(t, nil, "report", "create", "--geo-id", "R1", "--ad-sub-type", "rent")
	if res.err == nil || res.hits() != 0 {
		t.Fatalf("err = %v, %d requests", res.err, res.hits())
	}
}

func TestReportCreateRefusalsExitCodes(t *testing.T) {
	for code, exit := range map[string]int{
		"report_limit_reached": api.ExitQuota,
		"reports_not_in_plan":  api.ExitError,
		"no_data_for_area":     api.ExitError,
		"read_only_token":      api.ExitAuth,
	} {
		t.Run(code, func(t *testing.T) {
			res := run(t, answers(403, fmt.Sprintf(`{"error":%q,"message":"m","docs_url":"d"}`, code)),
				"report", "create", "--geo-id", "R1")
			mustExit(t, res, exit)
		})
	}
}

func TestReportCreateWithWait(t *testing.T) {
	var slept pauses
	res := runWith(t, reportAPI(answers(202, reportBody("pending")), answers(200, reportBody("ready"))),
		runOptions{sleep: slept.sleep}, "report", "create", "--geo-id", "R1", "--wait", "--json")

	mustSucceed(t, res)
	want := []string{"POST /public/v1/reports", "GET /public/v1/reports/12"}
	if !slices.Equal(methods(res), want) {
		t.Errorf("requests = %v, want %v", methods(res), want)
	}
	if !slices.Equal(slept, pauses{2 * time.Second}) {
		t.Errorf("pauses = %v", slept)
	}
	if res.stdout != reportBody("ready") {
		t.Errorf("stdout = %s, want the exact body of the last read", res.stdout)
	}
	contains(t, res.stderr, "report 12 requested")
	contains(t, res.stderr, "one use of it")
}

func TestReportWaitPollsUntilReady(t *testing.T) {
	var slept pauses
	// The second answer asks for no pause: a second is the least.
	fast := strings.Replace(reportBody("pending"), "2000", "10", 1)
	res := runWith(t, reportAPI(answers(200, reportBody("pending")), answers(200, fast), answers(200, reportBody("ready"))),
		runOptions{sleep: slept.sleep}, "report", "wait", "12")

	mustSucceed(t, res)
	if res.hits() != 3 || !slices.Equal(slept, pauses{2 * time.Second, time.Second}) {
		t.Errorf("%d reads, pauses %v", res.hits(), slept)
	}
	contains(t, res.stdout, "Valencia (city)")
	contains(t, res.stdout, "3 requests")
	contains(t, res.stderr, "is being built")
	missing(t, res.stdout, "is being built")
}

func TestReportWaitOfAFailedReport(t *testing.T) {
	var slept pauses
	res := runWith(t, reportAPI(answers(200, reportBody("pending")), answers(200, reportBody("failed"))),
		runOptions{sleep: slept.sleep}, "report", "wait", "12")

	mustExit(t, res, api.ExitError)
	contains(t, res.err.Error(), "The report was not produced.")
	contains(t, res.err.Error(), "generation_failed")
	contains(t, res.err.Error(), "cost nothing")
}

func TestReportWaitTimeout(t *testing.T) {
	var deadline time.Duration
	res := runWith(t, answers(200, reportBody("pending")), runOptions{
		sleep: func(ctx context.Context, _ time.Duration) error {
			at, _ := ctx.Deadline()
			deadline = time.Until(at)
			<-ctx.Done()
			return ctx.Err()
		},
	}, "report", "wait", "12", "--json", "--timeout", "300ms")

	mustExit(t, res, api.ExitError)
	contains(t, res.err.Error(), "still being built after 300ms")
	contains(t, res.err.Error(), "investviews report wait 12")
	if deadline <= 0 || deadline > 300*time.Millisecond {
		t.Errorf("deadline in %s, want the --timeout", deadline)
	}
	if res.stdout != reportBody("pending") {
		t.Errorf("stdout = %s, want the last answer", res.stdout)
	}
}

func TestReportWaitThatReadNothingDoesNotSayThatTheReportIsBeingBuilt(t *testing.T) {
	res := run(t, answers(200, reportBody("pending")), "report", "wait", "12", "--timeout", "0s")
	mustExit(t, res, api.ExitError)
	contains(t, res.err.Error(), "could not read report 12")
	missing(t, res.err.Error(), "being built")
}

func TestReportWaitThatTheAPIStopsSaysHowToGoOn(t *testing.T) {
	var slept pauses
	// The pause is over the longest that the client waits, so it gives up at once.
	limited := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "300")
		answers(429, `{"error":"rate_limited","message":"m","docs_url":"d"}`)(w, r)
	}
	res := runWith(t, reportAPI(answers(200, reportBody("pending")), limited), runOptions{sleep: slept.sleep}, "report", "wait", "12")
	mustExit(t, res, api.ExitError)
	contains(t, res.err.Error(), "To go on: investviews report wait 12")
}

func TestReportWaitRefusesAnUnknownStatus(t *testing.T) {
	res := run(t, answers(200, reportBody("lost")), "report", "wait", "12")
	mustExit(t, res, api.ExitError)
	contains(t, res.err.Error(), `"lost"`)
}

func TestReportDefaultTimeoutOutlastsTheServer(t *testing.T) {
	// The server ends a lost build after 15 minutes.
	if defaultReportTimeout <= 15*time.Minute {
		t.Errorf("default timeout = %s", defaultReportTimeout)
	}
}

func TestReportCreateRefusesATimeoutWithoutWait(t *testing.T) {
	res := run(t, nil, "report", "create", "--geo-id", "R1", "--timeout", "5m")
	mustExit(t, res, api.ExitError)
	contains(t, res.err.Error(), "--wait")
	if res.hits() != 0 {
		t.Errorf("sent %d requests, want 0", res.hits())
	}
}

func TestReportJSONOfAFailedReportKeepsTheBody(t *testing.T) {
	res := run(t, answers(200, reportBody("failed")), "report", "wait", "12", "--json")
	mustExit(t, res, api.ExitError)
	if res.stdout != reportBody("failed") {
		t.Errorf("stdout = %s, want the body", res.stdout)
	}
}

func TestReportJSONDoesNotReadTheSections(t *testing.T) {
	body := strings.Replace(reportBody("ready"), `"label":"Valencia (city)"`, `"label":{"en":"Valencia"}`, 1)
	res := run(t, answers(200, body), "report", "get", "12", "--json")
	mustSucceed(t, res)
	if res.stdout != body {
		t.Errorf("stdout = %s, want the body", res.stdout)
	}
}

func TestReportWaitCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	res := runWith(t, answers(200, reportBody("pending")), runOptions{
		ctx: ctx,
		sleep: func(ctx context.Context, _ time.Duration) error {
			cancel()
			<-ctx.Done()
			return ctx.Err()
		},
	}, "report", "wait", "12")

	if !errors.Is(res.err, context.Canceled) || res.hits() != 1 {
		t.Fatalf("err = %v after %d reads", res.err, res.hits())
	}
}

func TestReportWaitOfAnUnknownReportSaysNothingAboutGoingOn(t *testing.T) {
	res := run(t, answers(404, `{"error":"not_found","message":"m","docs_url":"d"}`), "report", "wait", "99")
	mustExit(t, res, api.ExitError)
	missing(t, res.err.Error(), "To go on")
}

func TestReportGet(t *testing.T) {
	t.Run("ready", func(t *testing.T) {
		res := run(t, answers(200, reportBody("ready")), "report", "get", "12")
		mustSucceed(t, res)
		for _, want := range []string{
			"Valencia (city)", "Q4 2026", "1 Oct 2026 – 31 Dec 2026", "EUR", "sale  €2,000/m²", "rent  €10.0/m²",
			"- Rent is 6% of price. Costs matter. Ask for the costs.", "investviews report get 12 --json > report.json",
		} {
			contains(t, res.stdout, want)
		}
	})
	t.Run("pending", func(t *testing.T) {
		res := run(t, answers(200, reportBody("pending")), "report", "get", "12")
		mustSucceed(t, res)
		contains(t, res.stdout, "report 12 — pending")
		contains(t, res.stdout, "Next: investviews report wait 12")
	})
	t.Run("failed", func(t *testing.T) {
		res := run(t, answers(200, reportBody("failed")), "report", "get", "12")
		mustExit(t, res, api.ExitError)
		contains(t, res.err.Error(), "generation_failed")
	})
	t.Run("404", func(t *testing.T) {
		res := run(t, answers(404, `{"error":"not_found","message":"The requested resource does not exist.","docs_url":"d"}`),
			"report", "get", "99")
		mustExit(t, res, api.ExitError)
		contains(t, res.err.Error(), "does not exist")
	})
	t.Run("not an id", func(t *testing.T) {
		res := run(t, nil, "report", "get", "abc")
		mustExit(t, res, api.ExitError)
		if res.hits() != 0 {
			t.Errorf("sent %d requests, want 0", res.hits())
		}
	})
}

func TestReportJSONIsTheExactBodyAndNotesGoToStderr(t *testing.T) {
	list := `{"next_cursor":null,   "results":[],"warnings":["x"]}`
	for name, tc := range map[string]struct {
		body string
		args []string
	}{
		"create": {reportBody("pending"), []string{"report", "create", "--geo-id", "R1"}},
		"get":    {reportBody("ready"), []string{"report", "get", "12"}},
		"wait":   {reportBody("ready"), []string{"report", "wait", "12"}},
		"list":   {list, []string{"report", "list"}},
		"all":    {list, []string{"report", "list", "--all"}},
	} {
		t.Run(name, func(t *testing.T) {
			res := run(t, answers(200, tc.body), append(tc.args, "--json")...)
			mustSucceed(t, res)
			if res.stdout != tc.body {
				t.Errorf("stdout = %s, want %s", res.stdout, tc.body)
			}
			contains(t, res.stderr, "cost:")
		})
	}
}

func listPage(id int, cursor string) string {
	return fmt.Sprintf(`{"results":[{"id":%d,"status":"ready","country":"es","geo_id":"R1","res":null,
 "created_at":"2027-01-02T10:27:40Z","valid_till":"2027-02-01T10:27:55Z","url":"u","new_field":%d}],"next_cursor":%s}`, id, id, cursor)
}

func TestReportList(t *testing.T) {
	t.Run("rows and next page", func(t *testing.T) {
		res := run(t, answers(200, listPage(12, `"abc"`)), "report", "list", "--limit", "1")
		mustSucceed(t, res)
		for _, want := range []string{
			"ID", "STATUS", "COUNTRY", "PLACE", "CREATED", "VALID UNTIL",
			"12", "ready", "R1", "2027-01-02T10:27:40Z", "2027-02-01T10:27:55Z",
			"More: investviews report list --cursor abc --limit 1",
		} {
			contains(t, res.stdout, want)
		}
		if res.lastQuery() != "limit=1" {
			t.Errorf("query = %q", res.lastQuery())
		}
	})
	t.Run("the cursor is sent back", func(t *testing.T) {
		res := run(t, answers(200, listPage(11, "null")), "report", "list", "--cursor", "abc")
		mustSucceed(t, res)
		missing(t, res.stdout, "More:")
		if res.lastQuery() != "cursor=abc" {
			t.Errorf("query = %q", res.lastQuery())
		}
	})
	t.Run("empty", func(t *testing.T) {
		res := run(t, answers(200, `{"results":[],"next_cursor":null}`), "report", "list")
		mustSucceed(t, res)
		contains(t, res.stdout, "No reports")
	})
	t.Run("all", func(t *testing.T) {
		res := run(t, reportAPI(answers(200, listPage(12, `"abc"`)), answers(200, listPage(11, "null"))),
			"report", "list", "--all", "--json")
		mustSucceed(t, res)
		if res.hits() != 2 || res.lastQuery() != "cursor=abc&limit=100" {
			t.Errorf("%d reads, last query %q", res.hits(), res.lastQuery())
		}
		contains(t, res.stdout, `"new_field":12`)
		contains(t, res.stdout, `"new_field":11`)
		contains(t, res.stdout, `"next_cursor":null`)
	})
	t.Run("all as text", func(t *testing.T) {
		res := run(t, reportAPI(answers(200, listPage(12, `"abc"`)), answers(200, listPage(11, "null"))), "report", "list", "--all")
		mustSucceed(t, res)
		contains(t, res.stdout, "\n12 ")
		contains(t, res.stdout, "\n11 ")
		missing(t, res.stdout, "More:")
	})
	t.Run("all stops on a repeated cursor", func(t *testing.T) {
		res := run(t, answers(200, listPage(12, `"abc"`)), "report", "list", "--all")
		if !errors.Is(res.err, api.ErrPagingStalled) {
			t.Errorf("err = %v", res.err)
		}
	})
}
