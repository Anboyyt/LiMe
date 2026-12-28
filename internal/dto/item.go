package dto

type QueryResult struct {
	Items            []*BaseItemDto `json:"Items"`
	TotalRecordCount int            `json:"TotalRecordCount"`
	StartIndex       int            `json:"StartIndex"`
}

// ChapterInfoDto 对应 Emby 的章节信息。SenPlayer 等 Emby 客户端靠
// MarkerType（IntroStart / IntroEnd / CreditsStart）显示跳过按钮。
type ChapterInfoDto struct {
	StartPositionTicks int64  `json:"StartPositionTicks"`
	Name               string `json:"Name,omitempty"`
	MarkerType         string `json:"MarkerType,omitempty"`
}

// MediaSegmentDto 对应 Jellyfin 10.10 的 MediaSegmentDto。
// Type 取值：Intro / Outro / Recap / Preview / Commercial。
type MediaSegmentDto struct {
	Id         string `json:"Id"`
	ItemId     string `json:"ItemId"`
	Type       string `json:"Type"`
	StartTicks int64  `json:"StartTicks"`
	EndTicks   int64  `json:"EndTicks"`
}

type BaseItemDto struct {
	Name        string `json:"Name"`
	ServerId    string `json:"ServerId"`
	Id          string `json:"Id"`
	DateCreated string `json:"DateCreated,omitempty"`
	// Emby/PanSave 的「入库通知」按更新时间匹配条目；这两个字段为 null
	// 时对方会把整个库都当候选。用 items.updated_at 填充。
	DateModified            string            `json:"DateModified"`
	DateLastSaved           string            `json:"DateLastSaved"`
	Container               string            `json:"Container,omitempty"`
	SortName                string            `json:"SortName"`
	OriginalTitle           string            `json:"OriginalTitle,omitempty"`
	PremiereDate            string            `json:"PremiereDate,omitempty"`
	ProductionYear          int               `json:"ProductionYear,omitempty"`
	TmdbId                  string            `json:"TmdbId,omitempty"`
	ProviderIds             map[string]string `json:"ProviderIds,omitempty"`
	RunTimeTicks            int64             `json:"RunTimeTicks,omitempty"`
	PrimaryImageAspectRatio float64           `json:"PrimaryImageAspectRatio,omitempty"`
	Genres                  []string          `json:"Genres"`
	People                  []PersonDto       `json:"People"`
	ImageTags               map[string]string `json:"ImageTags"`
	PrimaryImageTag         string            `json:"PrimaryImageTag,omitempty"`
	// PrimaryImageItemId 是 Emby 客户端取库封面的入口；缺省时部分客户端（Sen）
	// 不会去拼接 /Items/{id}/Images/Primary，表现为封面空白。
	PrimaryImageItemId string   `json:"PrimaryImageItemId,omitempty"`
	BackdropImageTags  []string `json:"BackdropImageTags"`
	// 单集/季本身没有背景图时，Jellyfin 客户端用父级剧集的背景图（横版卡片）。
	ParentBackdropItemId    string   `json:"ParentBackdropItemId,omitempty"`
	ParentBackdropImageTags []string `json:"ParentBackdropImageTags,omitempty"`
	// ThumbImageTag / ThumbImageItemId 是 Emby 的 16:9 横版缩略图入口。
	// 单集/季没有自己的横图时指向剧集背景图；Sen 等客户端的横版卡片、
	// 单集卡片会用 /Items/{ThumbImageItemId}/Images/Thumb?tag=... 取图。
	ThumbImageTag           string         `json:"ThumbImageTag,omitempty"`
	ThumbImageItemId        string         `json:"ThumbImageItemId,omitempty"`
	ImageBlurHashes         map[string]any `json:"ImageBlurHashes"`
	LocationType            string         `json:"LocationType"`
	CanDownload             bool           `json:"CanDownload"`
	Type                    string         `json:"Type"`
	MediaType               string         `json:"MediaType,omitempty"`
	IsFolder                bool           `json:"IsFolder"`
	// ChildCount 是直接子项数（剧→季数、季→集数）；
	// RecursiveItemCount 是剧的总集数。部分客户端靠它决定是否渲染集列表。
	ChildCount         *int `json:"ChildCount,omitempty"`
	RecursiveItemCount *int `json:"RecursiveItemCount,omitempty"`
	// MediaSourceCount 是片源数量；部分客户端用它判断条目是否可播放。
	MediaSourceCount int `json:"MediaSourceCount,omitempty"`
	// Chapters 是 Emby 的章节标记；SenPlayer 从 IntroStart/IntroEnd/CreditsStart 画跳过按钮。
	Chapters   []ChapterInfoDto `json:"Chapters,omitempty"`
	ParentId   string           `json:"ParentId,omitempty"`
	SeriesId   string           `json:"SeriesId,omitempty"`
	SeasonId   string           `json:"SeasonId,omitempty"`
	SeriesName string           `json:"SeriesName,omitempty"`
	SeasonName string           `json:"SeasonName,omitempty"`
	// 剧集卡片在 Web UI 里统一用剧集海报（2:3），单集自己的 Primary 是 16:9 截图。
	// 这两个字段是 Jellyfin 的标准字段，客户端也可以直接拿它拼图片地址。
	SeriesPrimaryImageTag    string   `json:"SeriesPrimaryImageTag,omitempty"`
	SeriesPrimaryImageItemId string   `json:"SeriesPrimaryImageItemId,omitempty"`
	IndexNumber              *int     `json:"IndexNumber,omitempty"`
	ParentIndexNumber        *int     `json:"ParentIndexNumber,omitempty"`
	CollectionType           string   `json:"CollectionType,omitempty"`
	Overview                 string   `json:"Overview,omitempty"`
	OfficialRating           string   `json:"OfficialRating,omitempty"`
	CommunityRating          *float64 `json:"CommunityRating,omitempty"`
	// Status 是剧集状态：Continuing / Ended。客户端用它显示「连载中/已完结」。
	Status       string           `json:"Status,omitempty"`
	UserData     *UserItemDataDto `json:"UserData"`
	MediaSources []MediaSourceDto `json:"MediaSources,omitempty"`
}

type PersonDto struct {
	Name            string            `json:"Name"`
	Id              string            `json:"Id"`
	Role            string            `json:"Role,omitempty"`
	Type            string            `json:"Type"`
	ImageTags       map[string]string `json:"ImageTags"`
	PrimaryImageTag string            `json:"PrimaryImageTag,omitempty"`
}

type UserItemDataDto struct {
	PlaybackPositionTicks int64    `json:"PlaybackPositionTicks"`
	PlayCount             int      `json:"PlayCount"`
	IsFavorite            bool     `json:"IsFavorite"`
	Played                bool     `json:"Played"`
	PlayedPercentage      *float64 `json:"PlayedPercentage,omitempty"`
	UnplayedItemCount     *int     `json:"UnplayedItemCount,omitempty"`
	LastPlayedDate        string   `json:"LastPlayedDate,omitempty"`
	Key                   string   `json:"Key"`
	ItemId                string   `json:"ItemId,omitempty"`
}

type MediaSourceDto struct {
	Protocol                   string           `json:"Protocol"`
	Id                         string           `json:"Id"`
	Path                       string           `json:"Path"`
	Type                       string           `json:"Type"`
	Name                       string           `json:"Name"`
	Container                  string           `json:"Container,omitempty"`
	Size                       int64            `json:"Size,omitempty"`
	Bitrate                    int64            `json:"Bitrate,omitempty"`
	IsRemote                   bool             `json:"IsRemote"`
	DirectStreamUrl            string           `json:"DirectStreamUrl,omitempty"`
	SupportsDirectPlay         bool             `json:"SupportsDirectPlay"`
	SupportsDirectStream       bool             `json:"SupportsDirectStream"`
	SupportsTranscoding        bool             `json:"SupportsTranscoding"`
	RunTimeTicks               int64            `json:"RunTimeTicks,omitempty"`
	MediaStreams               []MediaStreamDto `json:"MediaStreams"`
	DefaultAudioStreamIndex    *int             `json:"DefaultAudioStreamIndex,omitempty"`
	DefaultSubtitleStreamIndex *int             `json:"DefaultSubtitleStreamIndex,omitempty"`

	// jellyfin-sdk-kotlin 的 MediaSourceInfo 把下面这些字段定义为**无默认值的
	// 必填**，缺任何一个客户端都会整段反序列化失败（Flow 报 Deserialization
	// failed，首页随机推荐行也会静默消失）。值按 Jellyfin 对远程 HTTP 源的行为填。
	ReadAtNativeFramerate  bool   `json:"ReadAtNativeFramerate"`
	IgnoreDts              bool   `json:"IgnoreDts"`
	IgnoreIndex            bool   `json:"IgnoreIndex"`
	GenPtsInput            bool   `json:"GenPtsInput"`
	IsInfiniteStream       bool   `json:"IsInfiniteStream"`
	RequiresOpening        bool   `json:"RequiresOpening"`
	RequiresClosing        bool   `json:"RequiresClosing"`
	RequiresLooping        bool   `json:"RequiresLooping"`
	SupportsProbing        bool   `json:"SupportsProbing"`
	TranscodingSubProtocol string `json:"TranscodingSubProtocol"`
	HasSegments            bool   `json:"HasSegments"`
}

type MediaStreamDto struct {
	Type                      string   `json:"Type"`
	Index                     int      `json:"Index"`
	Codec                     string   `json:"Codec,omitempty"`
	Width                     int      `json:"Width,omitempty"`
	Height                    int      `json:"Height,omitempty"`
	BitRate                   int64    `json:"BitRate,omitempty"`
	BitDepth                  int      `json:"BitDepth,omitempty"`
	Channels                  int      `json:"Channels,omitempty"`
	RealFrameRate             *float64 `json:"RealFrameRate,omitempty"`
	AverageFrameRate          *float64 `json:"AverageFrameRate,omitempty"`
	VideoRange                string   `json:"VideoRange,omitempty"`
	VideoRangeType            string   `json:"VideoRangeType,omitempty"`
	VideoDoViTitle            string   `json:"VideoDoViTitle,omitempty"`
	DvVersionMajor            *int     `json:"DvVersionMajor,omitempty"`
	DvVersionMinor            *int     `json:"DvVersionMinor,omitempty"`
	DvProfile                 *int     `json:"DvProfile,omitempty"`
	DvLevel                   *int     `json:"DvLevel,omitempty"`
	RpuPresentFlag            *int     `json:"RpuPresentFlag,omitempty"`
	ElPresentFlag             *int     `json:"ElPresentFlag,omitempty"`
	BlPresentFlag             *int     `json:"BlPresentFlag,omitempty"`
	DvBlSignalCompatibilityId *int     `json:"DvBlSignalCompatibilityId,omitempty"`
	Hdr10PlusPresentFlag      *bool    `json:"Hdr10PlusPresentFlag,omitempty"`
	Profile                   string   `json:"Profile,omitempty"`
	Level                     *float64 `json:"Level,omitempty"`
	AspectRatio               string   `json:"AspectRatio,omitempty"`
	IsInterlaced              bool     `json:"IsInterlaced"`
	ColorPrimaries            string   `json:"ColorPrimaries,omitempty"`
	ColorTransfer             string   `json:"ColorTransfer,omitempty"`
	ColorSpace                string   `json:"ColorSpace,omitempty"`
	PixelFormat               string   `json:"PixelFormat,omitempty"`
	SampleRate                int      `json:"SampleRate,omitempty"`
	ChannelLayout             string   `json:"ChannelLayout,omitempty"`
	IsDefault                 bool     `json:"IsDefault"`
	IsForced                  bool     `json:"IsForced"`
	IsHearingImpaired         bool     `json:"IsHearingImpaired"`
	IsOriginal                bool     `json:"IsOriginal"`
	IsExternal                bool     `json:"IsExternal"`
	IsTextSubtitleStream      bool     `json:"IsTextSubtitleStream"`
	SupportsExternalStream    bool     `json:"SupportsExternalStream"`
	// 只能取 Encode/Embed/External/Hls/Drop，且不适用于普通音视频轨道。
	DeliveryMethod string `json:"DeliveryMethod,omitempty"`
	DeliveryUrl    string `json:"DeliveryUrl,omitempty"`
	Language       string `json:"Language,omitempty"`
	Title          string `json:"Title,omitempty"`
	DisplayTitle   string `json:"DisplayTitle"`
}
