package api

import (
	"encoding/json"
	"net/http"
	"testing"
)

// TestLoginResponseCoversKotlinSDKRequiredFields 守住 Flow / Afinity 这类基于
// jellyfin-sdk-kotlin 的客户端：生成模型里非空且无默认值的字段少一个，
// 客户端就只显示「Deserialization failed」，根本进不了主界面。
func TestLoginResponseCoversKotlinSDKRequiredFields(t *testing.T) {
	f := newUserFixture(t)

	rr := f.do(http.MethodPost, "/Users/AuthenticateByName",
		map[string]string{"Username": "bob", "Pw": "bob-pw"}, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("login = %d: %s", rr.Code, rr.Body.String())
	}

	var got map[string]json.RawMessage
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode auth result: %v", err)
	}

	session := mustObject(t, got, "SessionInfo")
	for _, key := range []string{
		"Id", "UserId", "UserName", "Client", "DeviceName", "DeviceId",
		"ApplicationVersion", "IsActive", "PlayableMediaTypes",
		"LastPlaybackCheckIn", "SupportsMediaControl", "HasCustomDeviceName",
		"SupportedCommands", "SupportsRemoteControl", "LastActivityDate",
	} {
		if _, ok := session[key]; !ok {
			t.Errorf("SessionInfo.%s missing", key)
		}
	}
	assertJSONArray(t, session, "PlayableMediaTypes")
	assertJSONArray(t, session, "SupportedCommands")

	user := mustObject(t, got, "User")
	for _, key := range []string{"Name", "ServerId", "Id", "Configuration", "Policy"} {
		if _, ok := user[key]; !ok {
			t.Errorf("User.%s missing", key)
		}
	}

	// UserConfiguration 的所有字段在 SDK 里都是必填。
	cfg := mustObject(t, user, "Configuration")
	for _, key := range []string{
		"AudioLanguagePreference", "PlayDefaultAudioTrack",
		"SubtitleLanguagePreference", "DisplayMissingEpisodes", "GroupedFolders",
		"SubtitleMode", "DisplayCollectionsView", "EnableLocalPassword",
		"OrderedViews", "LatestItemsExcludes", "MyMediaExcludes",
		"HidePlayedInLatest", "RememberAudioSelections",
		"RememberSubtitleSelections", "EnableNextEpisodeAutoPlay",
	} {
		if _, ok := cfg[key]; !ok {
			t.Errorf("Configuration.%s missing", key)
		}
	}
	assertJSONArray(t, cfg, "GroupedFolders")
	assertJSONArray(t, cfg, "OrderedViews")

	// UserPolicy 里 SDK 要求非空的布尔/整型/字符串字段。
	policy := mustObject(t, user, "Policy")
	for _, key := range []string{
		"IsAdministrator", "IsHidden", "IsDisabled", "EnableUserPreferenceAccess",
		"EnableRemoteControlOfOtherUsers", "EnableSharedDeviceControl",
		"EnableRemoteAccess", "EnableLiveTvManagement", "EnableLiveTvAccess",
		"EnableMediaPlayback", "EnableAudioPlaybackTranscoding",
		"EnableVideoPlaybackTranscoding", "EnablePlaybackRemuxing",
		"ForceRemoteSourceTranscoding", "EnableContentDeletion",
		"EnableContentDownloading", "EnableSyncTranscoding",
		"EnableMediaConversion", "EnableAllDevices", "EnableAllChannels",
		"EnableAllFolders", "InvalidLoginAttemptCount",
		"LoginAttemptsBeforeLockout", "MaxActiveSessions", "EnablePublicSharing",
		"RemoteClientBitrateLimit", "AuthenticationProviderId",
		"PasswordResetProviderId", "SyncPlayAccess",
	} {
		if _, ok := policy[key]; !ok {
			t.Errorf("Policy.%s missing", key)
		}
	}
}

func mustObject(t *testing.T, m map[string]json.RawMessage, key string) map[string]json.RawMessage {
	t.Helper()
	raw, ok := m[key]
	if !ok {
		t.Fatalf("%s missing", key)
	}
	var out map[string]json.RawMessage
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("%s is not an object: %v", key, err)
	}
	if out == nil {
		t.Fatalf("%s is null, want object", key)
	}
	return out
}

func assertJSONArray(t *testing.T, m map[string]json.RawMessage, key string) {
	t.Helper()
	raw, ok := m[key]
	if !ok {
		t.Errorf("%s missing", key)
		return
	}
	var arr []json.RawMessage
	if err := json.Unmarshal(raw, &arr); err != nil || arr == nil {
		t.Errorf("%s = %s, want array (not null)", key, raw)
	}
}
