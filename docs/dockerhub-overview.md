# LiMe

**轻量 Jellyfin 兼容媒体服务器 · 只适配 PanSave**

兼容 Jellyfin 客户端、爆米花、SenPlayer、VidHub —— **SenPlayer 体验最佳**。

当前版本 **v1.30.0**。

服务端代客户端跟一跳 PanSave 的 302；**外网直接访问 LiMe 就能播放**，
视频流不再绕经 PanSave 反向代理。

```
客户端 → LiMe → 302 → 115/123 CDN → 播放
```

默认自动开启：LiMe 在服务端把 PanSave 那一跳跟掉，直接把最终 CDN 地址交给
客户端 —— PanSave 的反代端口完全不用暴露到公网。PlaybackInfo 的
`DirectStreamUrl` 也会按客户端类型自动给 CDN 直链，起播再少一次 302 往返。
PanSave 慢或连不上时会自动回退原 302，不会把起播卡死。

两个开关都支持 `auto` / `true` / `false` 三态，不写就是 `auto`，不需要额外配置。
起播加速、播放鉴权、多人同播都可以在运维面板 `/web/` 的播放设置里调，保存即时生效。

> 服务端不接触视频字节、不转码、不缓存 URL。播放大库时 LiMe 几乎不占上传带宽。

## 特性

- **媒体库设置（v1.26）**：全局与单库分别设置「元数据语言」和「默认海报语言」（原语言 / 无字优先 / 指定语言 3 级回退），单库还可覆盖自动刮削、单集封面、封面样式、实时监控、合集折叠、默认剧集视图；添加 / 编辑媒体库改为 Emby 式弹窗（内容类型卡片、文件夹浏览器、高级设置折叠、生效摘要），支持按库「重下本库海报」「重新刮削本库」
- **媒体库管理（v1.26 / v1.27）**：Emby 式弹窗添加 / 编辑媒体库（目录浏览器、内容类型卡片、可折叠高级设置），单库可覆盖元数据语言、海报语言（原语言 / 无字优先 / 指定最多 3 语言按序回退）、自动刮削、单集封面、封面样式、实时监控、合集折叠、默认剧集视图；支持「补全缺失」「重下本库海报」「重新刮削本库」，列表显示生效摘要与最近扫描状态
- **玩法功能（v1.25 / v1.29）**：首页「玩法」卡片提供 **抽片机 / 盲盒**（按类型/分类/年份/评分随机抽一部，避开最近抽过的 20 部，分级条件下推 SQL 并在受限账号下自动补抽）、**追剧日历**（在追剧集下一集播出时间，新到货高亮，可导出 `.ics` 订阅到手机日历，按 RFC 5545 折行并带 12 小时刷新提示）与 **观影年报**（年度观看时长按年份独立累计，热力图、时段分布、类型口味、六枚徽章，可导出 1080×1920 海报 PNG）；独立 **AI 找片** 页面 `#/ai`（运维面板配置任意 OpenAI 兼容接口，把一句话需求解析成筛选条件再查本地库，类型名按可访问片库自动对齐），首页玩法区在配置后显示入口；详情页 **分享**（带签名的公开只读卡片链接，聊天软件直接出预览，禁止搜索引擎收录）与 **一起看**（房间号加入，主持人播放/暂停/拖动实时同步，带聊天，最多 16 人，校验库权限与分级，断线自动重连并补发最近聊天）；支持 PWA「添加到主屏幕」，入口页背景自动轮播（悬停暂停）
- **Jellyfin / Emby 兼容**：同时接受 `/emby/...` 前缀，PanSave 的 Emby 校验可直接通过
- **302 直连**：服务端只发重定向，不吃带宽、不做转码
- **多人同播**：同一视频第二台设备由 PanSave 自动分配网盘副本，避开同一直链并发 403（运维面板可开关，默认自动识别反代入口）
- **播放设置面板**：跟跳模式、DirectStreamUrl、播放鉴权、多人同播全部在 `/web/` 里调，保存即时生效，不用改 compose
- **下载 / 离线缓存**：兼容 `Items/{id}/Download`、`Items/{id}/File`，默认 302 到 CDN；`LIME_DOWNLOAD_MODE=proxy` 可兜底不跟 302 的下载器
- **STRM 索引**：扫描 `.strm`，自动识别电影 / 剧集 / 季 / 单集，同一部片多版本归并
- **多盘 / 多路径**：一个媒体库可包含多个文件夹；面板直接列出容器内已挂载的目录，下拉选中即可添加，不用手写路径；移除文件夹后，全量扫描会清掉该目录下的条目和播放记录
- **TMDB 刮削**：按目录里的 TMDB 标记（`{tmdb-ID}`、`[tmdbid=ID]`、`【TMDB-ID】` 等）精确刮削，海报、背景、Logo、简介、演员、评分
- **手动识别**：详情页按标题搜索 TMDB，选中结果或直接填 ID，自动改绑并重新刮削
- **自定义封面**：电影 / 剧集可在媒体界面或运维面板上传竖版封面与背景图，上传后加锁（刮削、手动识别、本地海报重扫、清晰度回填都不覆盖），剧集换图自动级联到季与单集（单集自有剧照保留）；可一键按 TMDB 恢复默认并解锁
- **后台任务**：概览卡片直接开始/停止扫描、刮削、备份、封面、图片回填、刮削重试；探测支持暂停/继续
- **待处理**：没 TMDB ID / 刮削失败 / 缺图 / 重复条目集中展示；支持单条重试、一键重试全部失败条目、一键补齐缺图，重复条目只提示不自动合并
- **图片尺寸**：海报 w342–original、剧照 w92–original 可选；单集封面可继承剧集大海报，也可单独用剧照
- **运维维护**：图片孤儿清理、任务历史、卡顿阈值面板可调、运行诊断
- **本地元数据**：识别同目录 `.nfo` 和 `poster.jpg` / `fanart.jpg`，本地优先；实时监控补读后到的 NFO / 海报，剧集根 `tvshow.nfo` 与图片写入剧集
- **演员按库分页**：`/Persons?ParentId=` 走物化索引，媒体库很大时 NGi 等工具也能快速拉取
- **实时监控**：新 `.strm` 落盘后自动入库并精准刮削，删除/改名同步清理；最后一个片源删除后播放记录保留一年，同文件重新入库自动迁回
- **片源优先 / 片源名称**：按分辨率 / HDR / DV / 编码等偏好重排片源（全局默认 + 用户覆盖）；版本列表显示平台和发布组，片源名称格式可配置
- **媒体信息**：详情页展示视频 / 音频 / 字幕轨道信息（编码、分辨率、帧率、码率、HDR、杜比视界、位深、语言、声道等），多片源可切换；首次打开详情或播放会短暂等待 ffprobe，当次即返回完整轨道并刷新条目 `DateModified`，SenPlayer 等客户端直接拿到完整信息
- **从库中移除**：运维面板与详情页支持单条从库中移除（只删数据库，不动 STRM / 网盘）
- **片头片尾**：章节 + 音频指纹 + TheIntroDB 三种来源，返回 `MediaSegments`，支持手动标记
- **多用户**：独立播放进度、收藏、已看状态，支持按库授权、并发上限、播放/下载开关、设备管理
- **访问控制**：按国家/省份白名单或黑名单放行，支持 IP/CIDR 清单、内网与管理员放行
- **相似推荐**：按类型 / 演员 / 评分 / 年份打分，电影推电影、剧集推剧集
- **电影合集**：TMDB 自动合集（新刮削顺带写入，存量电影用独立「合集回填」任务补齐）+ 手动合集，以 Jellyfin `BoxSet` 暴露给客户端；`/Views` 的「合集」视图带与媒体库同款的自动生成封面（跟随库封面样式）；封面生成器（LimeCine 等）可通过 `Images/Primary|Backdrop|Thumb` 写回「合集」视图与单个合集的自定义封面（上传后锁定，TMDB 回填不覆盖）；运维面板合集管理支持服务端分页与名称/TMDB ID 搜索（单部/空/隐藏合集只在后台管理，名称不再链接会 404 的客户端详情页）；合集详情海报/背景图按中文优先选择（TMDB 只标 zh，不区分简繁），默认每天 05:00 自动增量回填（设置页可改时间/关闭）；支持按媒体库查询合集，Web UI 合集页可按媒体库筛选、媒体库页有「本库合集」入口；电影库列表按 Emby/Jellyfin「分组显示合集」把合集成员折叠成合集条目（服务端开关 `collections_group_in_library` 默认开启，可在设置页或合集管理关闭，客户端显式传 `collapseBoxSetItems=false` / `GroupItemsIntoCollections=false` 时以客户端为准；收藏 / 已看 / 未看 / 继续观看等按用户状态列条目的查询不折叠）；总开关 / 自动合集开关 / 单合集隐藏三级可调
- **本地播放器**：可唤起 PotPlayer / VLC / MPV / IINA / Infuse，也可导出 m3u
- **播放通知与卡顿监控**：Telegram 推送播放事件，带 16:9 背景图；卡顿自动告警并落库
- **入库通知**：刮削后推送 Telegram，同剧同季多集合并、电影逐部通知，支持独立 Bot
- **自带 Web UI**：`/` 原生媒体界面，`/web/` 运维面板，无前端框架；详情页支持手动识别
- **健康检查**：`/health` 进程级；`/health/deep` 带数据库探测、uptime、goroutine 和内存快照
- **单二进制**：Go 静态编译，SQLite 存储，无外部数据库依赖

## 客户端兼容

| 客户端 | 状态 |
|---|---|
| **SenPlayer** | ✅ 最佳（针对性适配过） |
| VidHub | ✅ |
| 爆米花（Filmly） | ✅ |
| Infuse | ✅ |
| Jellyfin 官方 Android / Android TV | ⚠️ 基础可用（浏览 / 播放 / 续播正常，片头跳过按钮可显示） |
| jellyfin-web | ❌ 浏览器播不了 mkv / H.265（服务端不转码） |

## 快速开始

### Docker Compose（推荐）

新建 `docker-compose.yml` 粘贴即可，只改密码和 STRM 路径：

```yaml
services:
  lime:
    image: lixxh/lime:latest
    container_name: lime
    restart: unless-stopped
    ports:
      - "886:886"
    environment:
      TZ: Asia/Shanghai
      LIME_ADMIN_USER: "Lime"
      LIME_ADMIN_PASSWORD: "change-me"
    volumes:
      - ./data:/data
      - /path/to/your/strm:/strm:ro    # ← 你的 PanSave STRM 目录
```

媒体目录挂到容器内 `/strm`，LiMe 会按一级子目录（电影 / 剧集 / 动漫 …）
自动建库，不需要写 `LIME_LIBRARIES` 或 `LIME_LIBRARY_ROOTS`。

第二个媒体目录挂到 `/media` 或 `/strm/xxx`（不要和 `/strm` 用同一个容器路径），
然后在面板的媒体库管理里新建库，或把它加成现有库的第二个路径。

```bash
docker compose up -d
```

完整模板见 GitHub 仓库的 `docker-compose.standard.yml`。

### docker run

```bash
docker run -d --name lime \
  --restart unless-stopped \
  -p 886:886 \
  -v /path/to/data:/data \
  -v /path/to/strm:/strm:ro \
  -e LIME_ADMIN_USER=Lime \
  -e LIME_ADMIN_PASSWORD=change-me \
  lixxh/lime:latest
```

启动后打开 `http://<服务器IP>:886` 登录，运维面板在 `/web/`（仅管理员可进）。

> **首次登录**：账号 `Lime`，密码 `change-me`。这是公开的默认密码，登录后请立即修改。
> 仍在使用默认密码时，首页和面板都会显示提示；默认账号只在空数据库首次启动时创建。

### 无密码登录（可选，仅 IPv4 局域网）

面板 → 用户 → 详情 → 权限，可以给单个非管理员账号开启「允许无密码登录」。
开启后该账号无需密码，但只允许 `10/8`、`172.16/12`、`192.168/16`、`127/8`
的 IPv4 来源；公网和 IPv6 一律拒绝，token 也只能在上述内网使用。管理员账号不能开启。

## 常用环境变量

| 变量 | 说明 | 默认 |
|---|---|---|
| `LIME_ADMIN_USER` | 初始管理员 | `Lime` |
| `LIME_ADMIN_PASSWORD` | 初始密码（仅首次生效） | `change-me` |
| `LIME_LIBRARIES` | 媒体库定义：`名称\|容器内路径\|类型` | 自动按 `/strm`、`/media` 一级子目录建库 |
| `LIME_BACKUP_DIR` | 数据库每日快照目录，留空写数据目录 | 空 |
| `LIME_LOG_LEVEL` | 日志级别 `debug` / `info` / `warn` / `error` | `info` |
| `LIME_LOG_DIR` | 日志目录，自动轮转 | `<数据目录>/logs` |
| `LIME_LOG_FILE_MB` / `LIME_LOG_KEEP` | 单文件大小 / 保留份数；`0` 关闭文件日志 | `16` / `5` |
| `LIME_BACKUP_KEEP` | 备份保留份数 | `3` |
| `LIME_LIBRARY_ROOTS` | 面板新建库允许的根路径 | 空（不限制） |
| `LIME_TRUSTED_PROXIES` | 可信反代的 IP/CIDR，只采信这些来源的转发头 | 空 |
| `LIME_SCAN_ON_START` | 启动时全量扫描 | `true` |
| `LIME_SCAN_DAILY_AT` | 每日增量扫描时间 `HH:MM`，留空关闭 | 空（面板默认 03:30） |
| `LIME_REALTIME_MONITOR` | 实时监控媒体目录 | `true` |
| `LIME_REALTIME_RECONCILE` | 启动时磁盘与数据库对账 | `true` |
| `LIME_RESOLVE_REDIRECT` | 302 前先跟一跳 PanSave，直接给 CDN 地址；`auto` 500ms 超时并失败回退/熔断，`true` 严格，`false` 关闭 | `auto` |
| `LIME_PLAYBACK_DIRECT_URL` | `DirectStreamUrl` 直接给 CDN 直链；`auto` 只对会用该字段的客户端预解析，`true` 对所有客户端，`false` 关闭 | `auto` |
| `LIME_INTERNAL_URL` | PanSave 反代用的内网上游地址 | 空 |
| `LIME_PROXY_HOSTS` | PanSave Emby 反代的公网域名，逗号分隔，命中按反代场景处理 | 空 |
| `LIME_MEDIA_PATH_STRM` | `MediaSources[].Path` 返回 STRM 原文，供 PanSave 启用 115 复制同播；`auto` 只在请求来自内网反代时启用 | `auto` |
| `LIME_REWRITE_ENABLED` | 改写 STRM 里的 302 地址 | `false` |
| `LIME_REWRITE_FROM` / `LOCAL` / `PUBLIC` | 地址改写规则 | — |
| `LIME_STREAM_REQUIRE_AUTH` | 播放端点强制校验 token | `false` |
| `LIME_TMDB_API_KEY` | TMDB Key，留空关闭刮削 | 空 |
| `LIME_TMDB_PROXY` | TMDB 代理（国内需要，写宿主机 IP） | 空 |
| `LIME_SCRAPE_TIMEOUT` | 单次刮削上限，到点正常暂停 | `6h` |
| `LIME_SCRAPE_WORKERS` | 刮削并发数（1-8） | `3` |
| `LIME_SEGMENT_EXTRACT` | 是否提取片头片尾 | `true` |
| `LIME_SEGMENT_SCOPE` | 存量回填范围：`active`/`favorites`/`watching`/`recent`/`all` | `active` |
| `LIME_SEGMENT_AUTO_AFTER` | 观看多久后补齐整剧；`0` 关闭 | `10m` |
| `LIME_UPSTREAM_CONCURRENCY` | 访问 115/PanSave 的总并发硬上限（1-8） | `6` |
| `LIME_DIRECT_URL_CONCURRENCY` | 列表直链预热并发（1-6） | `4` |
| `LIME_BACKGROUND_CONCURRENCY` | 夜间后台任务并发上限（1-6） | `4` |
| `LIME_PLAYBACK_RESERVE` | 播放中给前台预留的并发 | `2` |
| `LIME_TG_BOT_TOKEN` / `LIME_TG_CHAT_ID` | Telegram 通知（也可在面板填写，面板优先） | 空 |
| `LIME_SQLITE_CACHE_MB` / `LIME_SQLITE_MMAP_MB` | SQLite 每连接页缓存 / mmap 大小 | `32` / `256` |

完整列表见 GitHub 仓库 README。

## 健康检查

- `GET /health`：进程级，返回版本
- `GET /health/deep`：查一次数据库，带 uptime、goroutine、内存和数据库延迟；数据库卡住时返回 503

## 镜像

- 平台：`linux/amd64`、`linux/arm64`
- 标签：`latest`、`1.23`、`1.23.x`、`edge`（`main` 分支自动构建）
- 基础镜像：`alpine` + `ffmpeg`（用于 ffprobe 探测和音频指纹）

## 链接

- GitHub：https://github.com/Anboyyt/LiMe
- Telegram 频道：https://t.me/Lime_see
- Telegram 群组：https://t.me/Lime_seee
- 许可证：MIT
- 注意：本项目按 Jellyfin 公开 API 契约独立实现，与 Jellyfin 项目无隶属关系

> 本页由 GitHub Actions 在 `docs/dockerhub-overview.md` 变更时自动同步到 Docker Hub。
