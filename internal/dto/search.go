package dto

// SearchHint 对应 Jellyfin / Emby 的 SearchHint。
// VidHub、SenPlayer 在 Emby 模式下搜演员走 /Search/Hints；
// 老版 Android TV 的搜索联想也用它。字段按官方 schema 给齐，
// 可空项保持 null，避免客户端解析失败。
type SearchHint struct {
	ItemId            string `json:"ItemId,omitempty"`
	Id                string `json:"Id,omitempty"`
	Name              string `json:"Name"`
	MatchedTerm       string `json:"MatchedTerm,omitempty"`
	IndexNumber       *int   `json:"IndexNumber"`
	ProductionYear    *int   `json:"ProductionYear"`
	ParentIndexNumber *int   `json:"ParentIndexNumber"`
	PrimaryImageTag   string `json:"PrimaryImageTag,omitempty"`
	Type              string `json:"Type"`
	IsFolder          bool   `json:"IsFolder"`
	RunTimeTicks      *int64 `json:"RunTimeTicks"`
	MediaType         string `json:"MediaType,omitempty"`
}

// SearchHintResult 是 /Search/Hints 的响应体。
type SearchHintResult struct {
	SearchHints      []SearchHint `json:"SearchHints"`
	TotalRecordCount int          `json:"TotalRecordCount"`
}
