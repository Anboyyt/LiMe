package store

import (
	"context"
	"encoding/json"
	"strings"
)

// genreNormalizeKey 记录存量类型名归一化是否已经跑过。
const genreNormalizeKey = "item_genres_normalize_v1"

// genreAliases 把 TMDB 多语言/合并类型名归一成中文常用名。
// 主要解决两类问题：
//   - 剧集返回 "Sci-Fi & Fantasy"、"War & Politics" 这类英文合并类型，
//     和电影的「科幻」「战争」分裂成两个筛选值；
//   - 同类合并类型（动作冒险、纪录）需要拆成用户更常搜的词。
//
// 一个名字可以映射成多个类型，例如 Sci-Fi & Fantasy -> 科幻 + 奇幻。
var genreAliases = map[string][]string{
	"Sci-Fi & Fantasy":   {"科幻", "奇幻"},
	"Science Fiction":    {"科幻"},
	"War & Politics":     {"战争"},
	"War":                {"战争"},
	"Romance":            {"爱情"},
	"Action":             {"动作"},
	"Adventure":          {"冒险"},
	"Action & Adventure": {"动作", "冒险"},
	"动作冒险":               {"动作", "冒险"},
	"Animation":          {"动画"},
	"Comedy":             {"喜剧"},
	"Crime":              {"犯罪"},
	"Documentary":        {"纪录片"},
	"Drama":              {"剧情"},
	"Family":             {"家庭"},
	"Fantasy":            {"奇幻"},
	"History":            {"历史"},
	"Horror":             {"恐怖"},
	"Music":              {"音乐"},
	"Mystery":            {"悬疑"},
	"Thriller":           {"惊悚"},
	"TV Movie":           {"电视电影"},
	"Western":            {"西部"},
	"Kids":               {"儿童"},
	"Reality":            {"真人秀"},
	"Talk":               {"脱口秀"},
	"Soap":               {"肥皂剧"},
	"News":               {"新闻"},
	"纪录":                 {"纪录片"},
}

// GenreAliasNames 返回所有会被归一化的旧类型名。
// 客户端升级前缓存的 GenreIds 用的是旧名字的哈希，需要把它们也映射回
// 归一化后的类型，否则旧筛选会变成空列表。
func GenreAliasNames() []string {
	out := make([]string, 0, len(genreAliases))
	for name := range genreAliases {
		out = append(out, name)
	}
	return out
}

// CanonicalGenres 归一化类型名并去重，保持原始顺序。
// 不在映射表里的名字原样保留（本地 NFO 的类型/标签不要动）。
func CanonicalGenres(names []string) []string {
	if len(names) == 0 {
		return nil
	}
	out := make([]string, 0, len(names))
	seen := make(map[string]bool, len(names))
	add := func(name string) {
		name = strings.TrimSpace(name)
		if name == "" || seen[name] {
			return
		}
		seen[name] = true
		out = append(out, name)
	}
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		if mapped, ok := genreAliases[name]; ok {
			for _, m := range mapped {
				add(m)
			}
			continue
		}
		add(name)
	}
	return out
}

// NormalizeItemGenres 把存量 TMDB 条目的类型名归一化，并写回 items.genres。
// items_genres 的更新触发器会同步 item_genres。
//
// 只处理 tmdb_id <> ” 的条目：本地 NFO 的类型可能是用户自定义标签，
// 不应被 TMDB 映射规则改写。
func (d *DB) NormalizeItemGenres(ctx context.Context) (int, error) {
	if v, err := d.GetSetting(ctx, genreNormalizeKey); err == nil && v == "done" {
		return 0, nil
	}

	changed := 0
	lastID := ""
	for {
		rows, err := d.QueryContext(ctx, `
SELECT id, genres FROM items
WHERE genres <> '' AND tmdb_id <> '' AND id > ?
ORDER BY id LIMIT 400`, lastID)
		if err != nil {
			return changed, err
		}
		defer rows.Close()
		type row struct{ id, genres string }
		batch := make([]row, 0, 400)
		for rows.Next() {
			var r row
			if err := rows.Scan(&r.id, &r.genres); err != nil {
				return changed, err
			}
			batch = append(batch, r)
		}
		if err := rows.Err(); err != nil {
			return changed, err
		}
		if len(batch) == 0 {
			break
		}
		lastID = batch[len(batch)-1].id

		tx, err := d.BeginTx(ctx, nil)
		if err != nil {
			return changed, err
		}
		for _, r := range batch {
			var names []string
			if err := json.Unmarshal([]byte(r.genres), &names); err != nil {
				continue
			}
			canon := CanonicalGenres(names)
			if sameStrings(names, canon) {
				continue
			}
			raw, err := json.Marshal(canon)
			if err != nil {
				continue
			}
			if _, err := tx.ExecContext(ctx, `UPDATE items SET genres = ? WHERE id = ?`,
				string(raw), r.id); err != nil {
				_ = tx.Rollback()
				return changed, err
			}
			changed++
		}
		if err := tx.Commit(); err != nil {
			return changed, err
		}
	}
	if err := d.SetSetting(ctx, genreNormalizeKey, "done"); err != nil {
		return changed, err
	}
	return changed, nil
}

func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
