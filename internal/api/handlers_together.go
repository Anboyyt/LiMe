package api

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	"lime/internal/store"
)

// 一起看（网页观影室）：主持人建房间，其他登录用户凭房间号加入，
// 主持人的播放 / 暂停 / 拖进度通过 WebSocket 同步给所有成员。
// 房间状态只存内存，进程重启即清空；视频仍然走各人自己的播放链路（302 直连）。

const (
	togetherCodeAlphabet     = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	togetherCodeLen          = 5
	togetherMaxMembers       = 16
	togetherRoomTTL          = 4 * time.Hour
	togetherChatMaxRunes     = 300
	togetherChatHistory      = 50 // 房间保留的最近聊天条数，新成员加入时补发
	togetherChatBurst        = 5  // 每个成员在时间窗内最多发这么多条聊天，防刷屏
	togetherChatWindow       = 2 * time.Second
	togetherReadDeadline     = 80 * time.Second
	togetherMaxPositionTicks = int64(86400) * 10_000_000 // 24 小时，防止异常位置值
)

type togetherMember struct {
	conn *wsClient
	user *store.User
	host bool

	// 聊天限流状态：只由该成员自己的读协程读写，不需要加锁。
	chatWindow time.Time
	chatCount  int
}

// allowChat 用固定时间窗给成员聊天限流：2 秒内最多 5 条。
// 只在该成员的 WebSocket 读协程里调用。
func (m *togetherMember) allowChat(now time.Time) bool {
	if m.chatWindow.IsZero() || now.Sub(m.chatWindow) >= togetherChatWindow {
		m.chatWindow = now
		m.chatCount = 1
		return true
	}
	if m.chatCount >= togetherChatBurst {
		return false
	}
	m.chatCount++
	return true
}

type togetherRoom struct {
	code          string
	itemID        string
	itemName      string
	playing       bool
	positionTicks int64
	updatedAt     int64 // unix 毫秒；客户端按它推算当前应播到的位置
	seq           uint64
	hostID        string
	hostName      string
	members       map[*wsClient]*togetherMember
	order         []*wsClient
	chat          []togetherChatOut // 最近聊天记录，只留内存
	touched       time.Time
}

type togetherMemberView struct {
	UserID string `json:"userId"`
	Name   string `json:"name"`
	Host   bool   `json:"host"`
}

type togetherRoomView struct {
	Code          string               `json:"code"`
	ItemID        string               `json:"itemId"`
	ItemName      string               `json:"itemName"`
	Playing       bool                 `json:"playing"`
	PositionTicks int64                `json:"positionTicks"`
	UpdatedAt     int64                `json:"updatedAt"`
	Seq           uint64               `json:"seq"`
	HostID        string               `json:"hostId"`
	HostName      string               `json:"hostName"`
	Members       []togetherMemberView `json:"members"`
}

type togetherStateOut struct {
	Type          string               `json:"type"` // state
	Code          string               `json:"code"`
	ItemID        string               `json:"itemId"`
	ItemName      string               `json:"itemName"`
	Playing       bool                 `json:"playing"`
	PositionTicks int64                `json:"positionTicks"`
	UpdatedAt     int64                `json:"updatedAt"`
	Seq           uint64               `json:"seq"`
	HostID        string               `json:"hostId"`
	HostName      string               `json:"hostName"`
	Members       []togetherMemberView `json:"members"`
}

type togetherChatOut struct {
	Type   string `json:"type"` // chat
	UserID string `json:"userId"`
	Name   string `json:"name"`
	Text   string `json:"text"`
	At     int64  `json:"at"`
}

type togetherClientMsg struct {
	Type          string `json:"type"`
	Playing       bool   `json:"playing"`
	PositionTicks int64  `json:"positionTicks"`
	ItemID        string `json:"itemId"`
	Text          string `json:"text"`
}

type togetherHub struct {
	mu    sync.Mutex
	rooms map[string]*togetherRoom
}

func newTogetherHub() *togetherHub {
	return &togetherHub{rooms: make(map[string]*togetherRoom)}
}

// togetherHub 懒初始化，兼容测试里直接构造的 Handler。
func (h *Handler) togetherHub() *togetherHub {
	if h.together != nil {
		return h.together
	}
	h.togetherOnce.Do(func() {
		if h.together == nil {
			h.together = newTogetherHub()
		}
	})
	return h.together
}

func (rm *togetherRoom) viewLocked() togetherRoomView {
	v := togetherRoomView{
		Code: rm.code, ItemID: rm.itemID, ItemName: rm.itemName,
		Playing: rm.playing, PositionTicks: rm.positionTicks, UpdatedAt: rm.updatedAt,
		Seq: rm.seq, HostID: rm.hostID, HostName: rm.hostName,
		Members: make([]togetherMemberView, 0, len(rm.order)),
	}
	for _, c := range rm.order {
		m := rm.members[c]
		if m == nil {
			continue
		}
		v.Members = append(v.Members, togetherMemberView{UserID: m.user.ID, Name: m.user.Name, Host: m.host})
	}
	return v
}

func (rm *togetherRoom) stateLocked() togetherStateOut {
	v := rm.viewLocked()
	return togetherStateOut{
		Type: "state", Code: v.Code, ItemID: v.ItemID, ItemName: v.ItemName,
		Playing: v.Playing, PositionTicks: v.PositionTicks, UpdatedAt: v.UpdatedAt,
		Seq: v.Seq, HostID: v.HostID, HostName: v.HostName, Members: v.Members,
	}
}

func (hub *togetherHub) pruneLocked(now time.Time) {
	for code, rm := range hub.rooms {
		if len(rm.members) == 0 && now.Sub(rm.touched) > togetherRoomTTL {
			delete(hub.rooms, code)
		}
	}
}

func randomTogetherCode() string {
	buf := make([]byte, togetherCodeLen)
	_, _ = rand.Read(buf)
	out := make([]byte, togetherCodeLen)
	for i, b := range buf {
		out[i] = togetherCodeAlphabet[int(b)%len(togetherCodeAlphabet)]
	}
	return string(out)
}

func (hub *togetherHub) create(itemID, itemName string, host *store.User) *togetherRoom {
	hub.mu.Lock()
	defer hub.mu.Unlock()
	now := time.Now()
	hub.pruneLocked(now)
	code := randomTogetherCode()
	for hub.rooms[code] != nil {
		code = randomTogetherCode()
	}
	rm := &togetherRoom{
		code: code, itemID: itemID, itemName: itemName,
		hostID: host.ID, hostName: host.Name,
		members: make(map[*wsClient]*togetherMember), touched: now,
	}
	hub.rooms[code] = rm
	return rm
}

// joinLocked 把连接加入房间；主持人身份只给房间创建者，且同一时间只有一人是主持人。
func (hub *togetherHub) joinLocked(rm *togetherRoom, user *store.User, conn *wsClient) *togetherMember {
	host := false
	if rm.hostID == user.ID {
		occupied := false
		for _, m := range rm.members {
			if m.host {
				occupied = true
				break
			}
		}
		host = !occupied
		if host {
			rm.hostName = user.Name
		}
	}
	m := &togetherMember{conn: conn, user: user, host: host}
	rm.members[conn] = m
	rm.order = append(rm.order, conn)
	rm.touched = time.Now()
	return m
}

func (hub *togetherHub) leave(rm *togetherRoom, conn *wsClient) {
	hub.mu.Lock()
	m := rm.members[conn]
	delete(rm.members, conn)
	for i, c := range rm.order {
		if c == conn {
			rm.order = append(rm.order[:i], rm.order[i+1:]...)
			break
		}
	}
	if m != nil && m.host {
		for _, c := range rm.order {
			if nm := rm.members[c]; nm != nil {
				nm.host = true
				rm.hostID = nm.user.ID
				rm.hostName = nm.user.Name
				break
			}
		}
	}
	rm.touched = time.Now()
	empty := len(rm.members) == 0
	if empty {
		delete(hub.rooms, rm.code)
	}
	hub.mu.Unlock()
	if !empty {
		hub.broadcastState(rm)
	}
}

func writeTogether(c *wsClient, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return c.write(0x1, raw)
}

func (hub *togetherHub) broadcastState(rm *togetherRoom) {
	hub.mu.Lock()
	if hub.rooms[rm.code] != rm {
		hub.mu.Unlock()
		return
	}
	msg := rm.stateLocked()
	conns := make([]*wsClient, 0, len(rm.order))
	for _, c := range rm.order {
		if rm.members[c] != nil {
			conns = append(conns, c)
		}
	}
	hub.mu.Unlock()
	raw, err := json.Marshal(msg)
	if err != nil {
		return
	}
	for _, c := range conns {
		_ = c.write(0x1, raw)
	}
}

func (hub *togetherHub) sendStateTo(rm *togetherRoom, conn *wsClient) {
	hub.mu.Lock()
	if hub.rooms[rm.code] != rm || rm.members[conn] == nil {
		hub.mu.Unlock()
		return
	}
	msg := rm.stateLocked()
	hub.mu.Unlock()
	_ = writeTogether(conn, msg)
}

// togetherChat 广播一条聊天消息，并保留最近若干条供新成员加入时补发。
func (hub *togetherHub) togetherChat(rm *togetherRoom, from *store.User, text string) {
	msg := togetherChatOut{Type: "chat", UserID: from.ID, Name: from.Name, Text: text, At: time.Now().UnixMilli()}
	hub.mu.Lock()
	if hub.rooms[rm.code] != rm {
		hub.mu.Unlock()
		return
	}
	rm.chat = append(rm.chat, msg)
	if len(rm.chat) > togetherChatHistory {
		rm.chat = append([]togetherChatOut(nil), rm.chat[len(rm.chat)-togetherChatHistory:]...)
	}
	rm.touched = time.Now()
	conns := make([]*wsClient, 0, len(rm.order))
	for _, c := range rm.order {
		if rm.members[c] != nil {
			conns = append(conns, c)
		}
	}
	hub.mu.Unlock()
	raw, err := json.Marshal(msg)
	if err != nil {
		return
	}
	for _, c := range conns {
		_ = c.write(0x1, raw)
	}
}

// togetherHandleMsg 处理一条客户端文本消息。
func (h *Handler) togetherHandleMsg(rm *togetherRoom, member *togetherMember, payload []byte) {
	var msg togetherClientMsg
	if err := json.Unmarshal(payload, &msg); err != nil {
		return
	}
	hub := h.togetherHub()
	switch msg.Type {
	case "ping":
		_ = writeTogether(member.conn, map[string]string{"type": "pong"})
		return
	case "chat":
		text := cleanChatText(msg.Text)
		if text != "" && member.allowChat(time.Now()) {
			hub.togetherChat(rm, member.user, text)
		}
		return
	case "resync":
		hub.sendStateTo(rm, member.conn)
		return
	case "sync", "item":
	default:
		return
	}
	// 只有主持人能改播放状态 / 换片。
	hub.mu.Lock()
	inRoom := rm.members[member.conn] == member
	isHost := inRoom && member.host
	hub.mu.Unlock()
	if !isHost {
		return
	}
	if msg.Type == "item" {
		h.togetherChangeItem(rm, member, msg.ItemID)
		return
	}
	hub.mu.Lock()
	if rm.members[member.conn] != member {
		hub.mu.Unlock()
		return
	}
	rm.playing = msg.Playing
	if msg.PositionTicks >= 0 {
		pos := msg.PositionTicks
		if pos > togetherMaxPositionTicks {
			pos = togetherMaxPositionTicks
		}
		rm.positionTicks = pos
	}
	rm.updatedAt = time.Now().UnixMilli()
	rm.seq++
	rm.touched = time.Now()
	hub.mu.Unlock()
	hub.broadcastState(rm)
}

// togetherChangeItem 主持人换片：只接受当前主持人有权访问的电影/单集，
// 换片后从头暂停；无权或条目无效时只回一条 error，不改变房间状态。
func (h *Handler) togetherChangeItem(rm *togetherRoom, member *togetherMember, itemID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	it, err := h.db.GetItem(ctx, undashID(itemID))
	if err != nil || (it.Type != store.TypeMovie && it.Type != store.TypeEpisode) ||
		!h.canAccessLibrary(ctx, member.user, it.LibraryID) || !ratingAllowed(member.user, it) {
		_ = writeTogether(member.conn, map[string]string{"type": "error", "message": "无法切换到该片源"})
		return
	}
	hub := h.togetherHub()
	hub.mu.Lock()
	if hub.rooms[rm.code] != rm {
		hub.mu.Unlock()
		return
	}
	rm.itemID, rm.itemName = it.ID, it.Name
	rm.playing = false
	rm.positionTicks = 0
	rm.updatedAt = time.Now().UnixMilli()
	rm.seq++
	rm.touched = time.Now()
	hub.mu.Unlock()
	hub.broadcastState(rm)
}

// cleanChatText 去控制字符、压空白、限长。
func cleanChatText(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			if r == '\n' || r == '\t' {
				b.WriteRune(' ')
			}
			continue
		}
		b.WriteRune(r)
	}
	out := strings.TrimSpace(strings.Join(strings.Fields(b.String()), " "))
	if rs := []rune(out); len(rs) > togetherChatMaxRunes {
		out = string(rs[:togetherChatMaxRunes])
	}
	return out
}

// webTogetherRooms 创建观影室：POST /web/api/together/rooms {"itemId":"..."}
func (h *Handler) webTogetherRooms(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	var body struct {
		ItemID string `json:"itemId"`
		ItemId string `json:"ItemId"`
	}
	if err := decodeOptionalJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid body")
		return
	}
	id := undashID(body.ItemID)
	if id == "" {
		id = undashID(body.ItemId)
	}
	ctx := r.Context()
	it, err := h.db.GetItem(ctx, id)
	if err != nil || !h.canAccessLibrary(ctx, user, it.LibraryID) || !ratingAllowed(user, it) ||
		(it.Type != store.TypeMovie && it.Type != store.TypeEpisode) {
		writeError(w, http.StatusNotFound, "item not found")
		return
	}
	rm := h.togetherHub().create(it.ID, it.Name, user)
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"Code": rm.code, "ItemId": it.ID, "ItemName": it.Name, "HostName": user.Name,
	})
}

// webTogetherRoom 房间信息：GET /web/api/together/rooms/{code}
func (h *Handler) webTogetherRoom(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	code := strings.ToUpper(strings.TrimSpace(r.PathValue("code")))
	hub := h.togetherHub()
	hub.mu.Lock()
	rm := hub.rooms[code]
	found := rm != nil
	var view togetherRoomView
	itemID := ""
	if found {
		itemID = rm.itemID
		view = rm.viewLocked()
	}
	hub.mu.Unlock()
	if !found {
		writeError(w, http.StatusNotFound, "room not found")
		return
	}
	// 房间号只有 5 位，不能只凭号码就把房间里的影片信息给任何登录用户；
	// 没有该片所在媒体库权限或分级不允许的用户按房间不存在处理。
	if it, err := h.db.GetItem(r.Context(), itemID); err != nil ||
		!h.canAccessLibrary(r.Context(), user, it.LibraryID) || !ratingAllowed(user, it) {
		writeError(w, http.StatusNotFound, "room not found")
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, http.StatusOK, view)
}

// togetherSocket 是观影室的 WebSocket：GET /web/api/together/ws?room=CODE&token=...
func (h *Handler) togetherSocket(w http.ResponseWriter, r *http.Request) {
	token := parseAuth(r).Token
	if token == "" {
		token = r.URL.Query().Get("token")
	}
	var user *store.User
	if token != "" {
		if u, err := h.db.UserByToken(r.Context(), token); err == nil {
			user = u
		}
	}
	if user == nil {
		writeError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}
	key := r.Header.Get("Sec-WebSocket-Key")
	if key == "" || !headerContains(r.Header, "Connection", "upgrade") {
		writeError(w, http.StatusBadRequest, "expected websocket upgrade")
		return
	}
	code := strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("room")))
	hub := h.togetherHub()
	hub.mu.Lock()
	rm := hub.rooms[code]
	reason := ""
	itemID := ""
	if rm == nil {
		reason = "room not found"
	} else {
		itemID = rm.itemID
		if len(rm.members) >= togetherMaxMembers {
			reason = "room is full"
		}
	}
	hub.mu.Unlock()
	if reason != "" {
		writeError(w, http.StatusNotFound, reason)
		return
	}
	// 加入房间前同样校验片源权限与分级：房间号泄露也拉不进不该看的片子。
	if it, err := h.db.GetItem(r.Context(), itemID); err != nil ||
		!h.canAccessLibrary(r.Context(), user, it.LibraryID) || !ratingAllowed(user, it) {
		writeError(w, http.StatusForbidden, "no access to this room")
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		writeError(w, http.StatusInternalServerError, "hijack unsupported")
		return
	}
	conn, rw, err := hj.Hijack()
	if err != nil {
		return
	}
	defer func() { _ = conn.Close() }()
	if err := writeWSHandshake(rw, key); err != nil {
		return
	}
	client := newWSClient(conn, user)

	hub.mu.Lock()
	if hub.rooms[code] != rm {
		hub.mu.Unlock()
		_ = client.write(0x8, nil)
		return
	}
	if len(rm.members) >= togetherMaxMembers {
		hub.mu.Unlock()
		_ = writeTogether(client, map[string]string{"type": "error", "message": "房间人数已满"})
		_ = client.write(0x8, nil)
		return
	}
	member := hub.joinLocked(rm, user, client)
	hist := append([]togetherChatOut(nil), rm.chat...)
	hub.mu.Unlock()
	defer hub.leave(rm, client)
	hub.broadcastState(rm)
	// 新成员（或断线重连回来的成员）补发最近聊天记录，只发给本人。
	for _, m := range hist {
		_ = writeTogether(client, m)
	}

	h.togetherReadLoop(client, rw.Reader, rm, member)
}

func writeWSHandshake(rw *bufio.ReadWriter, key string) error {
	sum := sha1.Sum([]byte(key + wsGUID))
	accept := base64.StdEncoding.EncodeToString(sum[:])
	if _, err := rw.WriteString("HTTP/1.1 101 Switching Protocols\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Accept: " + accept + "\r\n\r\n"); err != nil {
		return err
	}
	return rw.Flush()
}

func (h *Handler) togetherReadLoop(client *wsClient, r *bufio.Reader, rm *togetherRoom, member *togetherMember) {
	for {
		_ = client.conn.SetReadDeadline(time.Now().Add(togetherReadDeadline))
		opcode, payload, err := readWSFrame(r)
		if err != nil {
			return
		}
		switch opcode {
		case 0x8:
			_ = client.write(0x8, nil)
			return
		case 0x9:
			_ = client.write(0xA, payload)
		case 0xA:
		case 0x1:
			h.togetherHandleMsg(rm, member, payload)
		}
	}
}
