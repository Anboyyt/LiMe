package store

import (
	"context"
	"time"
)

// SetCollectionFavorite 设置用户对合集（BoxSet）的收藏状态；取消收藏时删除记录。
func (d *DB) SetCollectionFavorite(ctx context.Context, userID, collectionID string, favorite bool) error {
	if userID == "" || collectionID == "" {
		return nil
	}
	if !favorite {
		_, err := d.ExecContext(ctx, `DELETE FROM collection_favorites WHERE user_id = ? AND collection_id = ?`,
			userID, collectionID)
		return err
	}
	_, err := d.ExecContext(ctx, `
INSERT INTO collection_favorites (user_id, collection_id, created_at) VALUES (?, ?, ?)
ON CONFLICT(user_id, collection_id) DO NOTHING`, userID, collectionID, time.Now().Unix())
	return err
}

// CollectionFavoriteIDs 返回给定合集中当前用户已收藏的合集 ID 集合。
func (d *DB) CollectionFavoriteIDs(ctx context.Context, userID string, collectionIDs []string) (map[string]bool, error) {
	out := make(map[string]bool, len(collectionIDs))
	if userID == "" || len(collectionIDs) == 0 {
		return out, nil
	}

	// SQLite 变量数有上限，分批查。
	const chunk = 400
	for start := 0; start < len(collectionIDs); start += chunk {
		end := start + chunk
		if end > len(collectionIDs) {
			end = len(collectionIDs)
		}
		ids := collectionIDs[start:end]
		args := make([]any, 0, len(ids)+1)
		args = append(args, userID)
		for _, id := range ids {
			args = append(args, id)
		}
		err := func() error {
			rows, err := d.QueryContext(ctx, `SELECT collection_id FROM collection_favorites
WHERE user_id = ? AND collection_id IN (`+placeholders(len(ids))+`)`, args...)
			if err != nil {
				return err
			}
			// 每批查完立即关闭，defer 放循环里会拖到函数返回才释放。
			defer rows.Close()
			for rows.Next() {
				var id string
				if err := rows.Scan(&id); err != nil {
					return err
				}
				out[id] = true
			}
			return rows.Err()
		}()
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}
