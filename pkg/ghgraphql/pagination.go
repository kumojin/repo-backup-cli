package ghgraphql

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
)

type PageInfo struct {
	HasNextPage bool   `json:"hasNextPage"`
	EndCursor   string `json:"endCursor"`
}

type Connection struct {
	PageInfo PageInfo          `json:"pageInfo"`
	Nodes    []json.RawMessage `json:"nodes"`
}

type FetchPage func(ctx context.Context, after string) (Connection, error)

type SizedFetchPage func(ctx context.Context, after string, pageSize int) (Connection, error)

func HalvingPageSizeOnServerSideErrors(pageSize int, fetch SizedFetchPage) FetchPage {
	return func(ctx context.Context, after string) (Connection, error) {
		for size := pageSize; ; size /= 2 {
			page, err := fetch(ctx, after, size)
			if err == nil || size <= 1 || !aSmallerPageMaySucceed(err) {
				return page, err
			}
		}
	}
}

func aSmallerPageMaySucceed(err error) bool {
	return errors.Is(err, ErrServerSide) || errors.Is(err, ErrResponseTooLarge)
}

func Paginate(ctx context.Context, fetch FetchPage, visit func(node json.RawMessage) error) error {
	after := ""
	for {
		page, err := fetch(ctx, after)
		if err != nil {
			return err
		}

		for _, node := range page.Nodes {
			if err := visit(node); err != nil {
				return err
			}
		}

		if !page.PageInfo.HasNextPage {
			return nil
		}
		if err := checkCursorAdvances(after, page.PageInfo.EndCursor); err != nil {
			return err
		}
		after = page.PageInfo.EndCursor
	}
}

func CompleteConnection(ctx context.Context, node map[string]json.RawMessage, field string, fetch FetchPage) error {
	raw, present := node[field]
	if !present || string(raw) == "null" {
		return nil
	}

	var connection map[string]json.RawMessage
	if err := json.Unmarshal(raw, &connection); err != nil {
		return fmt.Errorf("failed to read the %s connection: %w", field, err)
	}

	var firstPage Connection
	if err := json.Unmarshal(raw, &firstPage); err != nil {
		return fmt.Errorf("failed to read the %s connection: %w", field, err)
	}

	nodes := firstPage.Nodes
	if nodes == nil {
		nodes = []json.RawMessage{}
	}

	for pageInfo := firstPage.PageInfo; pageInfo.HasNextPage; {
		page, err := fetch(ctx, pageInfo.EndCursor)
		if err != nil {
			return fmt.Errorf("failed to fetch the rest of the %s connection: %w", field, err)
		}
		nodes = append(nodes, page.Nodes...)
		if page.PageInfo.HasNextPage {
			if err := checkCursorAdvances(pageInfo.EndCursor, page.PageInfo.EndCursor); err != nil {
				return fmt.Errorf("failed to fetch the rest of the %s connection: %w", field, err)
			}
		}
		pageInfo = page.PageInfo
	}

	allNodes, err := json.Marshal(nodes)
	if err != nil {
		return err
	}
	delete(connection, "pageInfo")
	connection["nodes"] = allNodes

	completed, err := json.Marshal(connection)
	if err != nil {
		return err
	}
	node[field] = completed

	return nil
}

func checkCursorAdvances(previous string, next string) error {
	if next == "" || next == previous {
		return fmt.Errorf("GitHub reported another page but the cursor did not advance (%q)", next)
	}
	return nil
}
