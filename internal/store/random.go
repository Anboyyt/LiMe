package store

import (
	"context"
	"database/sql"
	"errors"
	"math/rand/v2"
	"strings"
)

// RandomFilter 是抽片机的筛选条件；零值字段表示不限。
type RandomFilter struct {
	LibraryIDs []string
	Type       string // Movie / Series；空表示两者皆可
	Genre      string
	YearFrom   int
	YearTo     int
	MinRating  float64
	ExcludeIDs []string
}

// randomWhere 拼出抽片用的 WHERE 子句与参数。
func (f RandomFilter) randomWhere() (string, []any) {
	clauses := []string{"1 = 1"}
	args := make([]any, 0, 12)
	if len(f.LibraryIDs) > 0 {
		clauses = append(clauses, "library_id IN ("+placeholders(len(f.LibraryIDs))+")")
		for _, id := range f.LibraryIDs {
			args = append(args, id)
		}
	}
	if f.Type != "" {
		clauses = append(clauses, "type = ?")
		args = append(args, f.Type)
	} else {
		clauses = append(clauses, "type IN (?, ?)")
		args = append(args, TypeMovie, TypeSeries)
	}
	if f.Genre != "" {
		clauses = append(clauses, "EXISTS (SELECT 1 FROM item_genres g WHERE g.item_id = items.id AND g.genre = ?)")
		args = append(args, f.Genre)
	}
	if f.YearFrom > 0 {
		clauses = append(clauses, "production_year >= ?")
		args = append(args, f.YearFrom)
	}
	if f.YearTo > 0 {
		clauses = append(clauses, "production_year <= ?")
		args = append(args, f.YearTo)
	}
	if f.MinRating > 0 {
		clauses = append(clauses, "community_rating >= ?")
		args = append(args, f.MinRating)
	}
	if len(f.ExcludeIDs) > 0 {
		clauses = append(clauses, "id NOT IN ("+placeholders(len(f.ExcludeIDs))+")")
		for _, id := range f.ExcludeIDs {
			args = append(args, id)
		}
	}
	return joinAnd(clauses), args
}

func joinAnd(clauses []string) string {
	return strings.Join(clauses, " AND ")
}

// RandomItems 从符合条件的条目里随机取 n 条（不重复）。
// 大库（数十万条）上不能 ORDER BY RANDOM() 全表排序：这里先 COUNT，
// 再取 n 个随机 OFFSET 各扫一次排序索引，代价和库大小基本无关。
func (d *DB) RandomItems(ctx context.Context, f RandomFilter, n int) ([]*Item, error) {
	if n <= 0 || n > 24 {
		n = 9
	}
	where, args := f.randomWhere()
	var total int
	if err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM items WHERE `+where, args...).Scan(&total); err != nil {
		return nil, err
	}
	if total == 0 {
		return []*Item{}, nil
	}
	if n > total {
		n = total
	}
	ids := make([]string, 0, n)
	for _, off := range pickRandomOffsets(total, n) {
		var id string
		q := `SELECT id FROM items WHERE ` + where + ` ORDER BY sort_name, id LIMIT 1 OFFSET ?`
		rowArgs := append(append(make([]any, 0, len(args)+1), args...), off)
		if err := d.QueryRowContext(ctx, q, rowArgs...).Scan(&id); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			return nil, err
		}
		ids = append(ids, id)
	}
	byID, err := d.ItemsByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make([]*Item, 0, len(ids))
	for _, id := range ids {
		if it, ok := byID[id]; ok {
			out = append(out, it)
		}
	}
	return out, nil
}

// pickRandomOffsets 从 [0,total) 里取 n 个互不相同的偏移量（升序）。
func pickRandomOffsets(total, n int) []int {
	seen := make(map[int]struct{}, n)
	offsets := make([]int, 0, n)
	for len(offsets) < n {
		off := rand.IntN(total)
		if _, ok := seen[off]; ok {
			continue
		}
		seen[off] = struct{}{}
		offsets = append(offsets, off)
	}
	for i := 1; i < len(offsets); i++ {
		for j := i; j > 0 && offsets[j] < offsets[j-1]; j-- {
			offsets[j], offsets[j-1] = offsets[j-1], offsets[j]
		}
	}
	return offsets
}
