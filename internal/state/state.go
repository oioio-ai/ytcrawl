// Package state owns ytcrawl's SQLite state (channels, queue, run history)
// via crawlkit/store connection hygiene.
package state

import (
	"context"
	"time"

	"github.com/openclaw/crawlkit/store"
)

const schema = `
create table if not exists channels (
  url      text primary key,
  added_at text not null
);
create table if not exists queue (
  id         integer primary key autoincrement,
  kind       text not null,
  url        text not null,
  enqueued_at text not null,
  last_error text not null default ''
);
create table if not exists runs (
  ts       text not null,
  ok       integer not null,
  ingested integer not null,
  failed   integer not null
);
`

// DB wraps the crawlkit store with ytcrawl's tables.
type DB struct {
	*store.Store
}

// Open opens (and creates) the state database.
func Open(ctx context.Context, path string) (*DB, error) {
	s, err := store.Open(ctx, store.Options{Path: path, Schema: schema})
	if err != nil {
		return nil, err
	}
	return &DB{Store: s}, nil
}

// Enqueue adds a work item; repeated identical pending items are ignored.
func (db *DB) Enqueue(ctx context.Context, kind, rawURL string) error {
	_, err := db.DB().ExecContext(ctx,
		`insert into queue (kind, url, enqueued_at)
		 select ?, ?, ?
		 where not exists (
		   select 1 from queue where kind = ? and url = ? and last_error = ''
		 )`,
		kind, rawURL, time.Now().UTC().Format(time.RFC3339), kind, rawURL)
	return err
}

// QueueItem is one pending work row.
type QueueItem struct {
	ID        int64
	Kind      string
	URL       string
	LastError string
}

// Pending returns all queued items in order.
func (db *DB) Pending(ctx context.Context) ([]QueueItem, error) {
	res, err := db.Query(ctx, `select id, kind, url, last_error from queue order by id`)
	if err != nil {
		return nil, err
	}
	items := make([]QueueItem, 0, len(res.Values))
	for _, v := range res.Values {
		id, _ := v["id"].(int64)
		kind, _ := v["kind"].(string)
		rawURL, _ := v["url"].(string)
		lastErr, _ := v["last_error"].(string)
		items = append(items, QueueItem{ID: id, Kind: kind, URL: rawURL, LastError: lastErr})
	}
	return items, nil
}

// ResolveQueue deletes a successfully processed queue row.
func (db *DB) ResolveQueue(ctx context.Context, id int64) error {
	_, err := db.DB().ExecContext(ctx, `delete from queue where id = ?`, id)
	return err
}

// FailQueue records an error on a queue row so it retries on a later run.
func (db *DB) FailQueue(ctx context.Context, id int64, errMessage string) error {
	_, err := db.DB().ExecContext(ctx, `update queue set last_error = ? where id = ?`, errMessage, id)
	return err
}

// AddChannel idempotently subscribes to a channel or playlist URL.
func (db *DB) AddChannel(ctx context.Context, rawURL string) (bool, error) {
	res, err := db.DB().ExecContext(ctx,
		`insert or ignore into channels (url, added_at) values (?, ?)`,
		rawURL, time.Now().UTC().Format(time.RFC3339))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// RemoveChannel unsubscribes a channel URL.
func (db *DB) RemoveChannel(ctx context.Context, rawURL string) error {
	_, err := db.DB().ExecContext(ctx, `delete from channels where url = ?`, rawURL)
	return err
}

// Channels lists subscribed channel URLs in insertion order.
func (db *DB) Channels(ctx context.Context) ([]string, error) {
	res, err := db.Query(ctx, `select url from channels order by rowid`)
	if err != nil {
		return nil, err
	}
	urls := make([]string, 0, len(res.Values))
	for _, v := range res.Values {
		if s, ok := v["url"].(string); ok {
			urls = append(urls, s)
		}
	}
	return urls, nil
}

// RecordRun appends a run-history row.
func (db *DB) RecordRun(ctx context.Context, ok bool, ingested, failed int) error {
	okInt := 0
	if ok {
		okInt = 1
	}
	_, err := db.DB().ExecContext(ctx,
		`insert into runs (ts, ok, ingested, failed) values (?, ?, ?, ?)`,
		time.Now().UTC().Format(time.RFC3339), okInt, ingested, failed)
	return err
}

// LastRun returns the most recent run row, or nil when none exist.
func (db *DB) LastRun(ctx context.Context) (*Run, error) {
	runs, err := db.RecentRuns(ctx, 1)
	if err != nil {
		return nil, err
	}
	if len(runs) == 0 {
		return nil, nil
	}
	r := runs[0]
	return &r, nil
}

// RecentRuns returns up to limit run rows, newest first.
func (db *DB) RecentRuns(ctx context.Context, limit int) ([]Run, error) {
	res, err := db.Query(ctx, `select ts, ok, ingested, failed from runs order by ts desc limit ?`, limit)
	if err != nil {
		return nil, err
	}
	runs := make([]Run, 0, len(res.Values))
	for _, v := range res.Values {
		ts, _ := v["ts"].(string)
		okInt, _ := v["ok"].(int64)
		ingested, _ := v["ingested"].(int64)
		failed, _ := v["failed"].(int64)
		runs = append(runs, Run{TS: ts, OK: okInt == 1, Ingested: int(ingested), Failed: int(failed)})
	}
	return runs, nil
}

// Run is one recorded pipeline run.
type Run struct {
	TS       string
	OK       bool
	Ingested int
	Failed   int
}

// Counts returns quick inventory totals for status payloads.
func (db *DB) Counts(ctx context.Context) (channels, queue int, err error) {
	res, err := db.Query(ctx, `select
		(select count(*) from channels) as channels,
		(select count(*) from queue) as queue`)
	if err != nil {
		return 0, 0, err
	}
	if len(res.Values) == 1 {
		c, _ := res.Values[0]["channels"].(int64)
		q, _ := res.Values[0]["queue"].(int64)
		return int(c), int(q), nil
	}
	return 0, 0, nil
}
