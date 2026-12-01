package metadata

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/kumojin/repo-backup-cli/pkg/ghgraphql"
)

const (
	topLevelPageSize = 25
	nestedPageSize   = 100
	nodesField       = "nodes"
)

//go:embed queries/*.graphql
var queryFiles embed.FS

type Querier interface {
	Query(ctx context.Context, query string, variables map[string]any, data any) error
}

type Exporter struct {
	client Querier
}

func NewExporter(client Querier) *Exporter {
	return &Exporter{client: client}
}

type nestedConnection struct {
	field     string
	query     string
	pageSize  int
	variables map[string]any
	children  []nestedConnection
}

func (c nestedConnection) followUpPageSize() int {
	if c.pageSize > 0 {
		return c.pageSize
	}
	return nestedPageSize
}

type exportRun struct {
	client          Querier
	nested          []nestedConnection
	cappedListNames []string
	warnings        []string
}

func (e *Exporter) newRun(nested []nestedConnection, cappedListNames []string) *exportRun {
	return &exportRun{client: e.client, nested: nested, cappedListNames: cappedListNames}
}

func (r *exportRun) query(ctx context.Context, query string, variables map[string]any, data any, connectionPath ...string) error {
	err := r.client.Query(ctx, query, variables, data)

	var partial *ghgraphql.PartialError
	if errors.As(err, &partial) {
		if affectsTheConnectionItself(partial, connectionPath) {
			return err
		}
		r.warnings = append(r.warnings, partial.Error())
		return nil
	}

	return err
}

func affectsTheConnectionItself(partial *ghgraphql.PartialError, connectionPath []string) bool {
	for _, graphQLErr := range partial.Errors {
		if len(graphQLErr.Path) <= len(connectionPath) {
			return true
		}
		if fmt.Sprint(graphQLErr.Path[len(connectionPath)]) != nodesField {
			return true
		}
	}
	return false
}

func (r *exportRun) writeConnection(ctx context.Context, out io.Writer, fetchTopLevel ghgraphql.FetchPage) error {
	array := newJSONArrayWriter(out)

	err := ghgraphql.Paginate(ctx, fetchTopLevel, func(raw json.RawMessage) error {
		node, err := r.completeNode(ctx, raw)
		if err != nil {
			return err
		}
		return array.add(node)
	})
	if err != nil {
		return err
	}

	return array.close()
}

func (r *exportRun) completeNode(ctx context.Context, raw json.RawMessage) (json.RawMessage, error) {
	if string(raw) == "null" {
		return raw, nil
	}

	var node map[string]json.RawMessage
	if err := json.Unmarshal(raw, &node); err != nil {
		return nil, fmt.Errorf("failed to read a node of the export: %w", err)
	}

	id, err := r.completeNestedConnections(ctx, node, r.nested)
	if err != nil {
		return nil, err
	}

	r.warnAboutCappedLists(id, node)

	return json.Marshal(node)
}

func (r *exportRun) completeNestedConnections(ctx context.Context, node map[string]json.RawMessage, nested []nestedConnection) (string, error) {
	var id string
	if err := json.Unmarshal(node["id"], &id); err != nil && len(nested) > 0 {
		return "", fmt.Errorf("node has no id to fetch its nested connections: %w", err)
	}

	for _, connection := range nested {
		if err := ghgraphql.CompleteConnection(ctx, node, connection.field, r.nestedPageFetcher(id, connection)); err != nil {
			return "", err
		}
		if len(connection.children) > 0 {
			if err := r.completeChildren(ctx, node, connection); err != nil {
				return "", err
			}
		}
	}

	return id, nil
}

func (r *exportRun) completeChildren(ctx context.Context, node map[string]json.RawMessage, connection nestedConnection) error {
	if raw, present := node[connection.field]; !present || string(raw) == "null" {
		return nil
	}

	var completed map[string]json.RawMessage
	if err := json.Unmarshal(node[connection.field], &completed); err != nil {
		return fmt.Errorf("failed to read the %s connection: %w", connection.field, err)
	}

	var children []map[string]json.RawMessage
	if err := json.Unmarshal(completed[nodesField], &children); err != nil {
		return fmt.Errorf("failed to read the %s connection: %w", connection.field, err)
	}

	for _, child := range children {
		if child == nil {
			continue
		}
		if _, err := r.completeNestedConnections(ctx, child, connection.children); err != nil {
			return err
		}
	}

	var err error
	if completed[nodesField], err = json.Marshal(children); err != nil {
		return err
	}
	node[connection.field], err = json.Marshal(completed)
	return err
}

func (r *exportRun) warnAboutCappedLists(id string, node map[string]json.RawMessage) {
	for _, name := range r.cappedListNames {
		var list struct {
			TotalCount int               `json:"totalCount"`
			Nodes      []json.RawMessage `json:"nodes"`
		}
		if err := json.Unmarshal(node[name], &list); err != nil {
			continue
		}
		if len(list.Nodes) < list.TotalCount {
			r.warnings = append(r.warnings, fmt.Sprintf("%s: %s cut off at %d of %d", id, name, len(list.Nodes), list.TotalCount))
		}
	}
}

func (r *exportRun) nestedPageFetcher(id string, connection nestedConnection) ghgraphql.FetchPage {
	return ghgraphql.HalvingPageSizeOnServerSideErrors(connection.followUpPageSize(), func(ctx context.Context, after string, pageSize int) (ghgraphql.Connection, error) {
		var data struct {
			Node map[string]*ghgraphql.Connection `json:"node"`
		}
		variables := map[string]any{"id": id, "after": after, "pageSize": pageSize}
		for name, value := range connection.variables {
			variables[name] = value
		}
		if err := r.query(ctx, connection.query, variables, &data, "node", connection.field); err != nil {
			return ghgraphql.Connection{}, fmt.Errorf("failed to fetch the %s of %s: %w", connection.field, id, err)
		}
		page := data.Node[connection.field]
		if page == nil {
			return ghgraphql.Connection{}, fmt.Errorf("GitHub returned no %s for %s", connection.field, id)
		}
		return *page, nil
	})
}

type connectionRoot struct {
	field     string
	variables map[string]any
	label     string
}

func repositoryRoot(owner string, name string) connectionRoot {
	return connectionRoot{field: "repository", variables: map[string]any{"owner": owner, "name": name}, label: owner + "/" + name}
}

func organizationRoot(login string) connectionRoot {
	return connectionRoot{field: "organization", variables: map[string]any{"login": login}, label: login}
}

type connectionPage struct {
	query     string
	field     string
	pageSize  int
	variables map[string]any
}

func (r *exportRun) rootPageFetcher(root connectionRoot, page connectionPage) ghgraphql.FetchPage {
	return ghgraphql.HalvingPageSizeOnServerSideErrors(page.pageSize, func(ctx context.Context, after string, pageSize int) (ghgraphql.Connection, error) {
		data := map[string]map[string]*ghgraphql.Connection{}
		variables := map[string]any{"pageSize": pageSize}
		for variable, value := range root.variables {
			variables[variable] = value
		}
		for variable, value := range page.variables {
			variables[variable] = value
		}
		if after != "" {
			variables["after"] = after
		}
		if err := r.query(ctx, page.query, variables, &data, root.field, page.field); err != nil {
			return ghgraphql.Connection{}, err
		}
		connection := data[root.field][page.field]
		if connection == nil {
			return ghgraphql.Connection{}, fmt.Errorf("GitHub returned no %s for %s", page.field, root.label)
		}
		return *connection, nil
	})
}

func mustReadQuery(name string) string {
	content, err := queryFiles.ReadFile("queries/" + name)
	if err != nil {
		panic(fmt.Sprintf("embedded GraphQL query %s is missing: %v", name, err))
	}
	return string(content)
}

type jsonArrayWriter struct {
	out     io.Writer
	started bool
}

func newJSONArrayWriter(out io.Writer) *jsonArrayWriter {
	return &jsonArrayWriter{out: out}
}

func (w *jsonArrayWriter) add(node json.RawMessage) error {
	separator := ",\n"
	if !w.started {
		separator = "[\n"
		w.started = true
	}
	return w.write(separator, string(node))
}

func (w *jsonArrayWriter) close() error {
	if !w.started {
		return w.write("[]")
	}
	return w.write("\n]")
}

func (w *jsonArrayWriter) write(parts ...string) error {
	for _, part := range parts {
		if _, err := io.WriteString(w.out, part); err != nil {
			return fmt.Errorf("failed to write the export: %w", err)
		}
	}
	return nil
}
