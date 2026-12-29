package repository

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeOutboxRow struct {
	ID          string
	AggregateID string
	EventType   string
	EventKey    string
	Payload     string
	Status      string
	RetryCount  int
	LastError   string
	NextRetryAt time.Time
	CreatedAt   time.Time
	UpdatedAt   time.Time
	PublishedAt *time.Time
}

type fakeOutboxDB struct {
	mu        sync.Mutex
	rows      []*fakeOutboxRow
	lastQuery string
}

func (f *fakeOutboxDB) find(id string) *fakeOutboxRow {
	for _, r := range f.rows {
		if r.ID == id {
			return r
		}
	}
	return nil
}

func (f *fakeOutboxDB) update(id string, expected time.Time, guardStatus, guardVersion bool, mutate func(*fakeOutboxRow)) driver.Result {
	f.mu.Lock()
	defer f.mu.Unlock()
	row := f.find(id)
	if row == nil {
		return driver.RowsAffected(0)
	}
	if guardStatus && row.Status != "PROCESSING" {
		return driver.RowsAffected(0)
	}
	if guardVersion && !row.UpdatedAt.Equal(expected) {
		return driver.RowsAffected(0)
	}
	mutate(row)
	return driver.RowsAffected(1)
}

func (f *fakeOutboxDB) claim(limit, maxRetry int, query string) ([][]driver.Value, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastQuery = query
	now := time.Now()
	const staleWindow = 60 * time.Second
	eligible := func(r *fakeOutboxRow) bool {
		switch r.Status {
		case "PENDING":
			return !r.NextRetryAt.After(now)
		case "PROCESSING":
			return r.UpdatedAt.Before(now.Add(-staleWindow))
		default:
			return false
		}
	}
	for _, r := range f.rows {
		if r.RetryCount >= maxRetry && eligible(r) {
			r.Status = "FAILED"
			if r.LastError == "" {
				r.LastError = "retry limit exceeded"
			}
		}
	}
	var candidates []*fakeOutboxRow
	for _, r := range f.rows {
		if r.RetryCount >= maxRetry || !eligible(r) {
			continue
		}
		blocked := false
		for _, o := range f.rows {
			if o == r || o.AggregateID != r.AggregateID {
				continue
			}
			if o.Status != "PENDING" && o.Status != "PROCESSING" {
				continue
			}
			if o.CreatedAt.Before(r.CreatedAt) || (o.CreatedAt.Equal(r.CreatedAt) && o.ID < r.ID) {
				blocked = true
				break
			}
		}
		if !blocked {
			candidates = append(candidates, r)
		}
	}
	sort.Slice(candidates, func(i, j int) bool {
		if !candidates[i].CreatedAt.Equal(candidates[j].CreatedAt) {
			return candidates[i].CreatedAt.Before(candidates[j].CreatedAt)
		}
		return candidates[i].ID < candidates[j].ID
	})
	if len(candidates) > limit {
		candidates = candidates[:limit]
	}
	incrementReclaim := strings.Contains(query, "CASE WHEN o.status = 'PROCESSING' THEN 1 ELSE 0 END")
	out := make([][]driver.Value, 0, len(candidates))
	for _, r := range candidates {
		wasProcessing := r.Status == "PROCESSING"
		r.Status = "PROCESSING"
		if incrementReclaim && wasProcessing {
			r.RetryCount++
		}
		r.UpdatedAt = now
		var lastErr driver.Value
		if r.LastError != "" {
			lastErr = r.LastError
		}
		out = append(out, []driver.Value{
			r.ID, r.AggregateID, r.EventType, r.EventKey, r.Payload,
			int64(r.RetryCount), lastErr, r.UpdatedAt,
		})
	}
	return out, nil
}

type fakeOutboxConnector struct{ db *fakeOutboxDB }

func (c fakeOutboxConnector) Connect(context.Context) (driver.Conn, error) {
	return &fakeOutboxConn{db: c.db}, nil
}
func (c fakeOutboxConnector) Driver() driver.Driver { return fakeOutboxDriver{} }

type fakeOutboxDriver struct{}

func (fakeOutboxDriver) Open(string) (driver.Conn, error) { return nil, errors.New("not implemented") }

type fakeOutboxConn struct{ db *fakeOutboxDB }

func (c *fakeOutboxConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("prepare unsupported")
}
func (c *fakeOutboxConn) Close() error              { return nil }
func (c *fakeOutboxConn) Begin() (driver.Tx, error) { return nil, errors.New("tx unsupported") }

func (c *fakeOutboxConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if !strings.Contains(query, "WITH expired_ids AS") {
		return nil, fmt.Errorf("unexpected query in outbox fake: %s", query)
	}
	limit := int(args[0].Value.(int64))
	maxRetry := int(args[1].Value.(int64))
	data, err := c.db.claim(limit, maxRetry, query)
	if err != nil {
		return nil, err
	}
	return &fakeOutboxRows{
		cols: []string{"id", "aggregate_id", "event_type", "event_key", "payload", "retry_count", "last_error", "updated_at"},
		data: data,
	}, nil
}

func (c *fakeOutboxConn) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	c.db.mu.Lock()
	c.db.lastQuery = query
	c.db.mu.Unlock()
	guardStatus := strings.Contains(query, "status='PROCESSING'")
	guardVersion := strings.Contains(query, "updated_at=$2")
	switch {
	case strings.Contains(query, "SET status='PUBLISHED'"):
		id, expected := args[0].Value.(string), args[1].Value.(time.Time)
		return c.db.update(id, expected, guardStatus, guardVersion, func(r *fakeOutboxRow) {
			r.Status = "PUBLISHED"
			now := time.Now()
			r.PublishedAt = &now
		}), nil
	case strings.Contains(query, "SET status='PENDING'"):
		id, expected := args[0].Value.(string), args[1].Value.(time.Time)
		next, reason := args[2].Value.(time.Time), args[3].Value.(string)
		incrementRetry := strings.Contains(query, "retry_count=retry_count+1")
		return c.db.update(id, expected, guardStatus, guardVersion, func(r *fakeOutboxRow) {
			r.Status = "PENDING"
			if incrementRetry {
				r.RetryCount++
			}
			r.NextRetryAt = next
			r.LastError = reason
		}), nil
	case strings.Contains(query, "SET status='FAILED'"):
		id, expected, reason := args[0].Value.(string), args[1].Value.(time.Time), args[2].Value.(string)
		return c.db.update(id, expected, guardStatus, guardVersion, func(r *fakeOutboxRow) {
			r.Status = "FAILED"
			r.LastError = reason
		}), nil
	case strings.Contains(query, "DELETE FROM outbox_event"):
		return driver.RowsAffected(0), nil
	default:
		return nil, fmt.Errorf("unexpected exec in outbox fake: %s", query)
	}
}

type fakeOutboxRows struct {
	cols []string
	data [][]driver.Value
	idx  int
}

func (r *fakeOutboxRows) Columns() []string { return r.cols }
func (r *fakeOutboxRows) Close() error      { return nil }
func (r *fakeOutboxRows) Next(dest []driver.Value) error {
	if r.idx >= len(r.data) {
		return io.EOF
	}
	copy(dest, r.data[r.idx])
	r.idx++
	return nil
}

func newFakeOutboxStore(t *testing.T) (*PGStore, *fakeOutboxDB) {
	t.Helper()
	fake := &fakeOutboxDB{}
	db := sql.OpenDB(fakeOutboxConnector{db: fake})
	t.Cleanup(func() { _ = db.Close() })
	return &PGStore{db: db}, fake
}
