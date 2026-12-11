package dto

// 字段名必须 PascalCase，数组必须是非 nil 的空切片。

type UserDto struct {
	Name                      string            `json:"Name"`
	ServerId                  string            `json:"ServerId"`
	Id                        string            `json:"Id"`
	HasPassword               bool              `json:"HasPassword"`
	HasConfiguredPassword     bool              `json:"HasConfiguredPassword"`
	HasConfiguredEasyPassword bool              `json:"HasConfiguredEasyPassword"`
	EnableAutoLogin           bool              `json:"EnableAutoLogin"`
	LastLoginDate             string            `json:"LastLoginDate,omitempty"`
	LastActivityDate          string            `json:"LastActivityDate,omitempty"`
	Configuration             UserConfiguration `json:"Configuration"`
	Policy                    UserPolicy        `json:"Policy"`
	PrimaryImageTag           *string           `json:"PrimaryImageTag"`
}

// UserConfiguration 对应 Jellyfin 的 UserConfiguration。
//
// jellyfin-sdk-kotlin 生成的模型中，下面这些字段都是非空且没有默认值：
// 少一个就抛 MissingFieldException，客户端统一显示「Deserialization failed」。
// 所以不能像以前那样返回空对象，字段必须给全。
type UserConfiguration struct {
	AudioLanguagePreference    string   `json:"AudioLanguagePreference"`
	PlayDefaultAudioTrack      bool     `json:"PlayDefaultAudioTrack"`
	SubtitleLanguagePreference string   `json:"SubtitleLanguagePreference"`
	DisplayMissingEpisodes     bool     `json:"DisplayMissingEpisodes"`
	GroupedFolders             []string `json:"GroupedFolders"`
	SubtitleMode               string   `json:"SubtitleMode"`
	DisplayCollectionsView     bool     `json:"DisplayCollectionsView"`
	EnableLocalPassword        bool     `json:"EnableLocalPassword"`
	OrderedViews               []string `json:"OrderedViews"`
	LatestItemsExcludes        []string `json:"LatestItemsExcludes"`
	MyMediaExcludes            []string `json:"MyMediaExcludes"`
	HidePlayedInLatest         bool     `json:"HidePlayedInLatest"`
	RememberAudioSelections    bool     `json:"RememberAudioSelections"`
	RememberSubtitleSelections bool     `json:"RememberSubtitleSelections"`
	EnableNextEpisodeAutoPlay  bool     `json:"EnableNextEpisodeAutoPlay"`
	CastReceiverId             *string  `json:"CastReceiverId"`
}

// DefaultUserConfiguration 与 Jellyfin 服务端新建用户的默认配置一致。
func DefaultUserConfiguration() UserConfiguration {
	return UserConfiguration{
		AudioLanguagePreference:    "",
		PlayDefaultAudioTrack:      true,
		SubtitleLanguagePreference: "",
		DisplayMissingEpisodes:     false,
		GroupedFolders:             []string{},
		SubtitleMode:               "Default",
		DisplayCollectionsView:     false,
		EnableLocalPassword:        false,
		OrderedViews:               []string{},
		LatestItemsExcludes:        []string{},
		MyMediaExcludes:            []string{},
		HidePlayedInLatest:         true,
		RememberAudioSelections:    true,
		RememberSubtitleSelections: true,
		EnableNextEpisodeAutoPlay:  true,
		CastReceiverId:             nil,
	}
}

type UserPolicy struct {
	IsAdministrator                  bool     `json:"IsAdministrator"`
	IsHidden                         bool     `json:"IsHidden"`
	IsDisabled                       bool     `json:"IsDisabled"`
	MaxParentalRating                *int     `json:"MaxParentalRating"`
	BlockedTags                      []string `json:"BlockedTags"`
	EnableUserPreferenceAccess       bool     `json:"EnableUserPreferenceAccess"`
	AccessSchedules                  []any    `json:"AccessSchedules"`
	BlockUnratedItems                []string `json:"BlockUnratedItems"`
	EnableRemoteControlOfOtherUsers  bool     `json:"EnableRemoteControlOfOtherUsers"`
	EnableSharedDeviceControl        bool     `json:"EnableSharedDeviceControl"`
	EnableRemoteAccess               bool     `json:"EnableRemoteAccess"`
	EnableLiveTvManagement           bool     `json:"EnableLiveTvManagement"`
	EnableLiveTvAccess               bool     `json:"EnableLiveTvAccess"`
	EnableMediaPlayback              bool     `json:"EnableMediaPlayback"`
	EnableAudioPlaybackTranscoding   bool     `json:"EnableAudioPlaybackTranscoding"`
	EnableVideoPlaybackTranscoding   bool     `json:"EnableVideoPlaybackTranscoding"`
	EnablePlaybackRemuxing           bool     `json:"EnablePlaybackRemuxing"`
	ForceRemoteSourceTranscoding     bool     `json:"ForceRemoteSourceTranscoding"`
	EnableContentDeletion            bool     `json:"EnableContentDeletion"`
	EnableContentDeletionFromFolders []string `json:"EnableContentDeletionFromFolders"`
	EnableContentDownloading         bool     `json:"EnableContentDownloading"`
	EnableSyncTranscoding            bool     `json:"EnableSyncTranscoding"`
	EnableMediaConversion            bool     `json:"EnableMediaConversion"`
	EnabledDevices                   []string `json:"EnabledDevices"`
	EnableAllDevices                 bool     `json:"EnableAllDevices"`
	EnabledChannels                  []string `json:"EnabledChannels"`
	EnableAllChannels                bool     `json:"EnableAllChannels"`
	EnabledFolders                   []string `json:"EnabledFolders"`
	EnableAllFolders                 bool     `json:"EnableAllFolders"`
	InvalidLoginAttemptCount         int      `json:"InvalidLoginAttemptCount"`
	LoginAttemptsBeforeLockout       int      `json:"LoginAttemptsBeforeLockout"`
	MaxActiveSessions                int      `json:"MaxActiveSessions"`
	EnablePublicSharing              bool     `json:"EnablePublicSharing"`
	BlockedMediaFolders              []string `json:"BlockedMediaFolders"`
	BlockedChannels                  []string `json:"BlockedChannels"`
	RemoteClientBitrateLimit         int      `json:"RemoteClientBitrateLimit"`
	AuthenticationProviderId         string   `json:"AuthenticationProviderId"`
	PasswordResetProviderId          string   `json:"PasswordResetProviderId"`
	// SyncPlayAccess 在 SDK 生成模型里是必填枚举，缺了登录响应直接解析失败。
	SyncPlayAccess string `json:"SyncPlayAccess"`
}

func DefaultPolicy(isAdmin bool) UserPolicy {
	return UserPolicy{
		IsAdministrator:                  isAdmin,
		IsHidden:                         false,
		IsDisabled:                       false,
		MaxParentalRating:                nil,
		BlockedTags:                      []string{},
		EnableUserPreferenceAccess:       true,
		AccessSchedules:                  []any{},
		BlockUnratedItems:                []string{},
		EnableRemoteControlOfOtherUsers:  false,
		EnableSharedDeviceControl:        true,
		EnableRemoteAccess:               true,
		EnableLiveTvManagement:           isAdmin,
		EnableLiveTvAccess:               true,
		EnableMediaPlayback:              true,
		EnableAudioPlaybackTranscoding:   false,
		EnableVideoPlaybackTranscoding:   false,
		EnablePlaybackRemuxing:           false,
		ForceRemoteSourceTranscoding:     false,
		EnableContentDeletion:            false,
		EnableContentDeletionFromFolders: []string{},
		EnableContentDownloading:         true,
		EnableSyncTranscoding:            false,
		EnableMediaConversion:            false,
		EnabledDevices:                   []string{},
		EnableAllDevices:                 true,
		EnabledChannels:                  []string{},
		EnableAllChannels:                true,
		EnabledFolders:                   []string{},
		EnableAllFolders:                 true,
		InvalidLoginAttemptCount:         0,
		LoginAttemptsBeforeLockout:       -1,
		MaxActiveSessions:                0,
		EnablePublicSharing:              false,
		BlockedMediaFolders:              []string{},
		BlockedChannels:                  []string{},
		RemoteClientBitrateLimit:         0,
		AuthenticationProviderId:         "Jellyfin.Server.Implementations.Users.DefaultAuthenticationProvider",
		PasswordResetProviderId:          "Jellyfin.Server.Implementations.Users.DefaultPasswordResetProvider",
		SyncPlayAccess:                   "CreateAndJoinGroups",
	}
}

type SessionInfoDto struct {
	Id                 string `json:"Id"`
	UserId             string `json:"UserId"`
	UserName           string `json:"UserName"`
	Client             string `json:"Client"`
	DeviceName         string `json:"DeviceName"`
	DeviceId           string `json:"DeviceId"`
	ApplicationVersion string `json:"ApplicationVersion"`
	// RemoteEndPoint 是客户端最后登录 IP，面板「正在播放」卡片展示用；
	// Jellyfin 的同名字段语义也是这个。
	RemoteEndPoint     string   `json:"RemoteEndPoint,omitempty"`
	IsActive           bool     `json:"IsActive"`
	PlayableMediaTypes []string `json:"PlayableMediaTypes"`

	// 下面三个字段在 jellyfin-sdk-kotlin 里是必填，缺任何一项登录响应
	// 都会抛 MissingFieldException，客户端只显示「Deserialization failed」。
	// 真实 Jellyfin 用 MinDateTime 表示「从未播放过」。
	LastPlaybackCheckIn  string `json:"LastPlaybackCheckIn"`
	SupportsMediaControl bool   `json:"SupportsMediaControl"`
	HasCustomDeviceName  bool   `json:"HasCustomDeviceName"`

	SupportedCommands     []string `json:"SupportedCommands"`
	SupportsRemoteControl bool     `json:"SupportsRemoteControl"`
	LastActivityDate      string   `json:"LastActivityDate"`

	// 仅 GET /Sessions 填充。
	NowPlayingItem *BaseItemDto        `json:"NowPlayingItem,omitempty"`
	PlayState      *PlayerStateInfoDto `json:"PlayState,omitempty"`
}

// MinDateTime 是 Jellyfin 表示「尚未发生」的时间戳，DateTimeSerializer 解析
// 失败时会落到 DateTime.MIN，客户端不会崩。
const MinDateTime = "0001-01-01T00:00:00.0000000Z"

type AuthenticationResult struct {
	User        *UserDto        `json:"User"`
	SessionInfo *SessionInfoDto `json:"SessionInfo"`
	AccessToken string          `json:"AccessToken"`
	ServerId    string          `json:"ServerId"`
	SessionId   string          `json:"SessionId"`
}
