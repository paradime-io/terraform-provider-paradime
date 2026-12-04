package client

import "context"

// connectionFields selects a connection's paging fields, as CONNECTION_FIELDS in the SDK.
const connectionFields = `
	totalCount
	pageInfo {
		endCursor
		hasNextPage
	}
`

// Connection is one page of a Relay-style connection.
type Connection[T any] struct {
	Edges []struct {
		Node T `json:"node"`
	} `json:"edges"`
	TotalCount int `json:"totalCount"`
	PageInfo   struct {
		EndCursor   *string `json:"endCursor"`
		HasNextPage bool    `json:"hasNextPage"`
	} `json:"pageInfo"`
}

// collect reads every page fetch returns, starting after no cursor.
func collect[T any](ctx context.Context, fetch func(ctx context.Context, after *string) (*Connection[T], error)) ([]T, error) {
	var all []T
	var after *string
	for {
		page, err := fetch(ctx, after)
		if err != nil {
			return nil, err
		}
		if page == nil {
			return all, nil
		}
		for _, edge := range page.Edges {
			all = append(all, edge.Node)
		}
		next := page.PageInfo.EndCursor
		if !page.PageInfo.HasNextPage || next == nil || *next == "" || (after != nil && *next == *after) {
			return all, nil
		}
		after = next
	}
}
