package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
)

// The report endpoints. They have their own limit, the report limit of the
// account, and never spend the /stats quota.

// reportSelection is the JSON body of POST /reports: one territory.
type reportSelection struct {
	GeoID    string   `json:"geo_id,omitempty"`
	H3       []string `json:"h3,omitempty"`
	Lat      *float64 `json:"lat,omitempty"`
	Lng      *float64 `json:"lng,omitempty"`
	RadiusKm *float64 `json:"radius_km,omitempty"`
	Res      *int     `json:"res,omitempty"`
}

// CreateReport asks for the market report of one territory. Only the selector
// of params is sent: a report takes no filters.
//
// ⚠️ A new report is one use of the report limit, so this call is never sent
// again after a network error or a 5xx. See safeToRepeat.
//
// Meta.Status is 202 for a report that is being built, and 200 for one that is
// ready or failed already.
func (c *Client) CreateReport(ctx context.Context, params StatsParams) (*Report, error) {
	if _, err := params.selector(); err != nil {
		return nil, err
	}
	body, err := json.Marshal(reportSelection{
		GeoID: params.GeoID, H3: params.H3,
		Lat: params.Lat, Lng: params.Lng, RadiusKm: params.RadiusKm, Res: params.Res,
	})
	if err != nil {
		return nil, err
	}
	return c.report(ctx, request{method: http.MethodPost, path: string(EndpointReports), body: body})
}

// Report reads one report of this account.
func (c *Client) Report(ctx context.Context, id int64) (*Report, error) {
	return c.report(ctx, request{path: string(EndpointReports) + "/" + strconv.FormatInt(id, 10)})
}

func (c *Client) report(ctx context.Context, req request) (*Report, error) {
	var out Report
	body, meta, err := c.sendRaw(ctx, req)
	if err != nil {
		return nil, err
	}
	if err := decode(req.path, body, &out); err != nil {
		return nil, err
	}
	out.Meta, out.Raw = meta, body
	return &out, nil
}

// Reports reads one page of the reports of this account, newest first. An
// empty cursor is the first page; a limit of 0 is the server's default.
func (c *Client) Reports(ctx context.Context, cursor string, limit int) (*ReportList, error) {
	query := url.Values{}
	setString(query, "cursor", cursor)
	setPositive(query, "limit", limit)

	req := request{path: string(EndpointReports), query: query}
	var out ReportList
	body, meta, err := c.sendRaw(ctx, req)
	if err != nil {
		return nil, err
	}
	if err := decode(req.path, body, &out); err != nil {
		return nil, err
	}
	out.Meta, out.Raw = meta, body
	return &out, nil
}
