package api

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

const pendingReport = `{"id":12,"status":"pending","country":"es","geo_id":"R1","res":null,
 "created_at":"2027-01-02T10:27:40Z","generated_at":null,"valid_till":null,"error_code":null,
 "error_message":null,"url":"/public/v1/reports/12","poll_after_ms":2000,"report":null}`

func TestCreateReportPostsTheSelectorAsJSON(t *testing.T) {
	lat, lng, radius, res := 39.46, -0.376, 5.0, 8
	for name, tc := range map[string]struct {
		params StatsParams
		body   string
	}{
		"place":  {StatsParams{GeoID: "R1"}, `{"geo_id":"R1"}`},
		"cells":  {StatsParams{H3: []string{"613498079267520511", "613498079269617663"}}, `{"h3":["613498079267520511","613498079269617663"]}`},
		"circle": {StatsParams{Lat: &lat, Lng: &lng, RadiusKm: &radius, Res: &res}, `{"lat":39.46,"lng":-0.376,"radius_km":5,"res":8}`},
		// A report takes no filters.
		"filters are not sent": {StatsParams{GeoID: "R1", AdSubType: "rent", Currency: "USD"}, `{"geo_id":"R1"}`},
	} {
		t.Run(name, func(t *testing.T) {
			var body, contentType string
			rec := newClient(t, func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				body, contentType = string(b), r.Header.Get("Content-Type")
				writeJSON(w, 202, pendingReport)
			})

			got, err := rec.client.CreateReport(context.Background(), tc.params)
			if err != nil {
				t.Fatalf("CreateReport: %v", err)
			}
			if last := rec.last(); last.Method != http.MethodPost || last.Path != "/public/v1/reports" || last.Query != "" {
				t.Errorf("sent %s %s?%s", last.Method, last.Path, last.Query)
			}
			if body != tc.body || contentType != "application/json" {
				t.Errorf("body = %s (%s), want %s", body, contentType, tc.body)
			}
			if got.ID != 12 || got.Status != ReportPending || got.PollAfterMs != 2000 || got.Meta.Status != 202 {
				t.Errorf("report = %+v", got)
			}
			if string(got.Raw) != pendingReport {
				t.Errorf("Raw = %s, want the body as sent", got.Raw)
			}
		})
	}
}

func TestCreateReportRefusesTwoSelectorsAndNoneLocally(t *testing.T) {
	rec := newClient(t, func(http.ResponseWriter, *http.Request) {})
	for _, params := range []StatsParams{{}, {GeoID: "R1", H3: []string{"613498079267520511"}}} {
		var invalid *ValidationError
		if _, err := rec.client.CreateReport(context.Background(), params); !errors.As(err, &invalid) {
			t.Errorf("CreateReport(%+v) = %v, want a ValidationError", params, err)
		}
	}
	if rec.hits() != 0 {
		t.Errorf("sent %d requests, want 0", rec.hits())
	}
}

func TestReportAndReportsReadByIDAndByPage(t *testing.T) {
	rec := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		freeHeaders(w)
		if r.URL.Path == "/public/v1/reports" {
			writeJSON(w, 200, `{"results":[{"id":12,"status":"ready","country":"es","url":"/public/v1/reports/12"}],"next_cursor":"abc"}`)
			return
		}
		writeJSON(w, 200, pendingReport)
	})

	report, err := rec.client.Report(context.Background(), 12)
	if err != nil || rec.last().Path != "/public/v1/reports/12" || report.ID != 12 {
		t.Fatalf("Report = %+v, %v (path %s)", report, err, rec.last().Path)
	}

	list, err := rec.client.Reports(context.Background(), "xyz", 10)
	if err != nil || rec.last().Query != "cursor=xyz&limit=10" {
		t.Fatalf("Reports: %v (query %s)", err, rec.last().Query)
	}
	if len(list.Results) != 1 || list.NextCursor == nil || *list.NextCursor != "abc" {
		t.Errorf("list = %+v", list)
	}
	if _, err := rec.client.Reports(context.Background(), "", 0); err != nil || rec.last().Query != "" {
		t.Errorf("first page: %v (query %q)", err, rec.last().Query)
	}
}

// ⚠️ A new report spends the report limit. A POST that may have reached the
// server is never sent again.
func TestAReportPostIsNotRepeatedAfterAServerOrNetworkError(t *testing.T) {
	for name, handler := range map[string]http.HandlerFunc{
		"500": func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, 500, `{"error":"internal_error","message":"x","docs_url":"d"}`)
		},
		"502": func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(502) },
		"dropped connection": func(w http.ResponseWriter, _ *http.Request) {
			panic(http.ErrAbortHandler)
		},
	} {
		t.Run(name, func(t *testing.T) {
			rec := newClient(t, handler)
			if _, err := rec.client.CreateReport(context.Background(), StatsParams{GeoID: "R1"}); err == nil {
				t.Fatal("want an error")
			}
			if rec.hits() != 1 || len(rec.sleeps) != 0 {
				t.Errorf("sent %d POSTs, want 1", rec.hits())
			}
		})
	}
}

// A 429 refused the request, so nothing can happen twice.
func TestAReportPostIsRepeatedAfterA429(t *testing.T) {
	calls := 0
	var bodies []string
	rec := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(b))
		if calls++; calls == 1 {
			w.Header().Set("Retry-After", "3")
			writeJSON(w, 429, `{"error":"rate_limited","message":"slow","docs_url":"d"}`)
			return
		}
		writeJSON(w, 202, pendingReport)
	})
	if _, err := rec.client.CreateReport(context.Background(), StatsParams{GeoID: "R1"}); err != nil {
		t.Fatalf("CreateReport: %v", err)
	}
	if rec.hits() != 2 || bodies[1] != bodies[0] {
		t.Errorf("sent %d POSTs with bodies %q, want the same body twice", rec.hits(), bodies)
	}
}

func TestReportErrorCodes(t *testing.T) {
	for name, tc := range map[string]struct {
		status int
		body   string
		want   error
		exit   int
		hint   string
	}{
		"not in plan": {403, `{"error":"reports_not_in_plan","message":"m","docs_url":"d"}`, ErrReportsNotInPlan, ExitError, "stats"},
		"limit": {403, `{"error":"report_limit_reached","message":"m","docs_url":"d","limit":30,"used":30,"resets_on":"2027-02-01"}`,
			ErrReportLimitReached, ExitQuota, "(30 of 30); it starts again on 2027-02-01"},
		"no data":        {422, `{"error":"no_data_for_area","message":"m","docs_url":"d"}`, ErrNoDataForArea, ExitError, "Nothing was charged"},
		"not available":  {422, `{"error":"reports_not_available","message":"m","docs_url":"d"}`, ErrReportsNotAvailable, ExitError, "stats"},
		"read only":      {403, `{"error":"read_only_token","message":"m","docs_url":"d"}`, ErrReadOnlyToken, ExitAuth, "read-only"},
		"too many cells": {422, `{"error":"too_many_hexes","message":"m","docs_url":"d"}`, ErrTooManyHexes, ExitError, "cell budget"},
		"unknown report": {404, `{"error":"not_found","message":"m","docs_url":"d"}`, ErrNotFound, ExitError, ""},
	} {
		t.Run(name, func(t *testing.T) {
			rec := newClient(t, func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, tc.status, tc.body) })
			_, err := rec.client.CreateReport(context.Background(), StatsParams{GeoID: "R1"})
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			apiErr, _ := AsAPIError(err)
			if got := ExitCode(err); got != tc.exit {
				t.Errorf("exit = %d, want %d", got, tc.exit)
			}
			if tc.hint != "" {
				if !strings.Contains(apiErr.Hint(), tc.hint) {
					t.Errorf("hint %q does not mention %q", apiErr.Hint(), tc.hint)
				}
			}
		})
	}
}
