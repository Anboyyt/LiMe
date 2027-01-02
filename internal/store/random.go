package store

import (
	"context"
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
	// MaxRatingScore > 0 时只抽未分级（rating_score = 0）或分级不高于它的条目，
	// 对应家长分级的「(rating_score = 0 OR rating_score <= N)」口径。
	MaxRatingScore int
	ExcludeIDs     []string
}

// randomWhere 拼出抽片用的 WHERE 子句与参数。
func (f RandomFilter) randomWhere() (string, []any) {
	clauses := []string{"1 = 1"}
	args := make([]any, 0, 16)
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
	if f.MaxRatingScore > 0 {
		clauses = append(clauses, "(rating_score = 0 OR rating_score <= ?)")
		args = append(args, f.MaxRatingScore)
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

// RandomItems 从符合条件的条目里随机取 n 条（不重复），返回顺序即随机顺序。
//
// 用单条 ORDER BY RANDOM() LIMIT n：SQLite 对带 LIMIT 的 RANDOM() 排序只维护
// 一个大小为 n 的有界堆，整表只扫一遍。不要改回「先 COUNT 再三/九次随机
// OFFSET」——每次 OFFSET 都要重新扫描并排序（临时 B 树，常溢出到磁盘），
// 30 万条库实测比单条随机查询慢一个数量级以上。
func (d *DB) RandomItems(ctx context.Context, f RandomFilter, n int) ([]*Item, error) {
	if n <= 0 || n > 24 {
		n = 9
	}
	where, args := f.randomWhere()
	q := `SELECT id FROM items WHERE ` + where + ` ORDER BY RANDOM() LIMIT ?`
	ids, err := func() ([]string, error) {
		rows, err := d.QueryContext(ctx, q, append(args, n)...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		out := make([]string, 0, n)
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return nil, err
			}
			out = append(out, id)
		}
		return out, rows.Err()
	}()
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return []*Item{}, nil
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
