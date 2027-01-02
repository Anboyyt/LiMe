# LiMe

[![docker](https://github.com/Anboyyt/LiMe/actions/workflows/docker.yml/badge.svg)](https://github.com/Anboyyt/LiMe/actions/workflows/docker.yml)
[![GitHub Release](https://img.shields.io/github/v/release/Anboyyt/LiMe?sort=semver)](https://github.com/Anboyyt/LiMe/releases)
[![Docker Pulls](https://img.shields.io/docker/pulls/lixxh/lime)](https://hub.docker.com/r/lixxh/lime)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)
[![Telegram Channel](https://img.shields.io/badge/Telegram-Channel-26A5E4?logo=telegram&logoColor=white)](https://t.me/Lime_see)
[![Telegram Chat](https://img.shields.io/badge/Telegram-Chat-229ED9?logo=telegram&logoColor=white)](https://t.me/Lime_seee)

**轻量 Jellyfin 兼容媒体服务器 · 只适配 PanSave**

兼容 Jellyfin 客户端、爆米花、SenPlayer、VidHub —— **SenPlayer 体验最佳**。

最新版本 **v1.30.3** · [更新记录](#更新记录) · [Docker Hub](https://hub.docker.com/r/lixxh/lime)

服务端代客户端跟一跳 PanSave 的 302；**外网直接访问 LiMe 就能播放**，
视频流不再绕经 PanSave 反向代理。

```
客户端 → LiMe → 302 → 115/123 CDN → 播放
```

默认自动开启：LiMe 在服务端把 PanSave 那一跳跟掉，直接把最终 CDN 地址交给客户端
—— PanSave 的 16868 端口完全不用暴露到公网。PanSave 慢或连不上时会自动回退原 302，
不会把起播卡死。

> 服务端不接触视频字节、不转码、不缓存 URL。播放大库时 LiMe 几乎不占上传带宽。

---

## 目录

- [为什么是 LiMe](#为什么是-lime)
- [功能特性](#功能特性)
- [快速开始](#快速开始)
- [客户端兼容](#客户端兼容)
- [Web 界面](#web-界面)
- [片头片尾](#片头片尾)
- [媒体库管理](#媒体库管理)
- [运维面板](#运维面板)
- [访问控制](#访问控制)
- [本地播放器唤起](#本地播放器唤起)
- [配置项](#配置项)
- [播放链路](#播放链路)
- [刮削](#刮削)
- [本地元数据](#本地元数据-nfo--本地图片)
- [外挂字幕](#外挂字幕)
- [多版本合并](#多版本合并)
- [搜索](#搜索)
- [部署模式](#部署模式)
- [更新记录](#更新记录)
- [已实现接口](#已实现接口)
- [本地开发](#本地开发)
- [目录结构](#目录结构)
- [社区与许可证](#社区与许可证)

---

## 为什么是 LiMe

- **只为「网盘 STRM + 302」这一件事**。不接云盘 API、不做转码、不缓存直链，
  云盘那层全部交给 PanSave，LiMe 只负责索引和协议。
- **29 万条 STRM 能扫**。流式 `WalkDir` + 12 个解析 worker + 批量事务，
  实测 29 万条约 2 秒完成启动对账，扫描内存不随文件数线性增长。
- **出网带宽几乎为零**。播放时只回一个 302，视频字节从 CDN 直进客户端，
  NAS 不承担中转。
- **复用官方客户端生态**。实现 Jellyfin 兼容 API，Android / Android TV /
  Infuse / VidHub / SenPlayer / 爆米花都能直接连。
- **单二进制 + SQLite**。Go 静态编译，无 CGO、无外部数据库、无前端构建链。

## 功能特性

| 能力 | 说明 |
|---|---|
| Jellyfin / Emby 兼容 | 同时接受 `/emby/...` 前缀，PanSave 的 Emby 配置校验可直接通过 |
| 302 直连 | 服务端只发重定向，不碰视频字节；默认 auto 在服务端跟掉 PanSave 一跳，失败/超时回退原 302 |
| 多人同播 | 同一视频第二个设备由 PanSave 分配 115 网盘副本，避开同一直链并发 403；自动识别反代入口，也可在面板手动指定 |
| 播放设置面板 | 跟跳模式、DirectStreamUrl、播放鉴权、多人同播全部在 `/web/` 里调，保存即时生效，不用改 compose |
| 片源优先 | 按分辨率 / HDR / DV / 编码等偏好重排片源，支持全局默认与用户单独覆盖；客户端指定片源 ID 时仍以指定为准 |
| 片源名称 | 版本列表显示平台和发布组；片源名称可选完整 / 标准 / 紧凑 / 极简格式，也可自定义字段与顺序，保存即时生效 |
| 媒体信息 | 详情页展示视频 / 音频 / 字幕轨道信息（编码、分辨率、帧率、码率、HDR、位深、语言、声道等），多片源可切换 |
| 健康检查 | `/health` 进程级；`/health/deep` 带数据库探测、uptime、goroutine 和内存快照，供容器 healthcheck 使用 |
| 下载 / 离线缓存 | 客户端通过 `/Items/{id}/Download`、`/Items/{id}/File` 下载原片；默认 302 到 CDN，不占 NAS 带宽，`proxy` 模式可兜底不跟 302 的下载器 |
| STRM 索引 | 扫描 `.strm`，自动识别电影 / 剧集 / 季 / 单集，支持多版本归并 |
| 多盘 / 多路径 | 一个媒体库可包含多个文件夹；面板直接列出容器内已挂载的目录，下拉选中即可添加，不用手写路径 |
| TMDB 刮削 | 按目录里的 TMDB 标记（`{tmdb-ID}`、`[tmdbid=ID]`、`【TMDB-ID】` 等）精确刮削，海报 / 背景 / Logo / 简介 / 演员 |
| 手动识别 | 详情页按标题搜索 TMDB，选中结果即可改绑并重新刮削；目录名缺 `{tmdb-ID}` 也能救回来 |
| 自定义封面 | 电影 / 剧集可上传竖版封面与背景图（存 `data/images` 并加锁，刮削 / 手动识别 / 本地海报重扫 / 清晰度回填都不覆盖）；剧集换图自动级联到季与单集（单集自有剧照保留）；可一键按 TMDB 恢复默认并解锁 |
| 图片尺寸 | 海报可选 w342 / w500 / w780 / original，剧照可选 w92 / w185 / w300 / original；单集封面可继承剧集海报，也可单独下载剧照 |
| 待处理 | 没 TMDB ID、刮削失败、缺图、重复条目集中展示；支持单条重试、一键重试全部失败条目、一键补齐缺图；重复条目只提示不自动合并 |
| 运维维护 | 图片孤儿清理、扫描/刮削/备份任务历史、卡顿阈值面板可调、运行诊断；支持从库中移除单条（只删数据库，不动 STRM / 网盘） |
| 本地元数据 | 识别同目录 `.nfo` 与 `poster.jpg` / `fanart.jpg`，本地优先；实时监控补读后到的 NFO / 海报，剧集根目录 `tvshow.nfo` 与图片写入剧集 |
| 实时监控 | 新 `.strm` 落盘即增量解析并精准刮削，删除/改名同步清理；最后一个片源删除后播放记录保留一年，同文件重新入库自动迁回 |
| 语言与海报 | 元数据语言（标题 / 简介 / 演员名 / 类型名 / Logo，默认 `zh-CN`）与海报语言相互独立：海报可选原语言、无字优先或指定最多 3 个语言按顺序回退，背景图 / Logo / 剧照不受影响；全局默认可在「系统 → 语言与海报」修改，每个媒体库可在「编辑 → 高级设置」单独覆盖 |
| 片头片尾 | 章节 + 音频指纹两种来源，返回 `MediaSegments`，支持手动标记 |
| 入库通知 | 刮削完成后推送 Telegram，同剧同季多集合并，电影逐部通知；可选独立 Bot |
| 多用户 | 独立进度、收藏、已看状态；按库授权、并发上限、播放/下载开关、设备管理与一键下线 |
| 访问控制 | 按国家/省份白名单或黑名单放行，支持 IP/CIDR 清单、内网与管理员放行 |
| 相似推荐 | 按类型 / 演员 / 评分 / 年份打分，电影只推电影、剧集只推剧集 |
| 电影合集 | TMDB 自动合集（`belongs_to_collection`，新刮削顺带写入，存量电影用独立「合集回填」任务补齐）+ 手动合集；以 Jellyfin `BoxSet` 暴露给客户端；`/Views` 的「合集」视图带与媒体库同款的自动生成封面（跟随库封面样式 `collage` / `minimal` / `latest` 与封面文字设置）；封面生成器可通过 `POST /Items/{id}/Images/Primary\|Backdrop` 写回「合集」视图与单个合集的自定义封面（加锁，TMDB 回填不覆盖）；总开关 / 自动合集开关 / 单合集隐藏三级可调；按用户库权限与分级过滤；合集海报/背景图按中文优先选择（TMDB 只标 zh，不区分简繁），默认每天 05:00 自动增量回填（设置页可改时间/关闭）；支持按媒体库查询合集与 Web UI 合集页按库筛选、媒体库页「本库合集」入口；电影库列表按 Emby/Jellyfin「分组显示合集」把合集成员折叠成合集条目（服务端开关 `collections_group_in_library` 默认开启，设置页或合集管理可关闭，客户端显式传 `collapseBoxSetItems=false`/`GroupItemsIntoCollections=false` 时以客户端为准；收藏 / 已看 / 未看 / 继续观看等按用户状态列条目的查询不折叠） |
| 本地播放器 | 唤起 PotPlayer / VLC / MPV / IINA / Infuse，也可导出 m3u |
| 自带 Web UI | `/` 原生媒体界面，`/web/` 运维面板，均无前端框架 |
| 单二进制 | Go 静态编译 + SQLite，镜像约 150MB（含 ffmpeg） |

---

## 快速开始

预构建镜像由 GitHub Actions 发布，支持 `linux/amd64` 和 `linux/arm64`。

### 方式一：Docker Compose（推荐）

新建 `docker-compose.yml`，粘贴下面这段，只改密码和 `volumes` 里的 STRM 路径：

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

> **首次登录**：账号 `Lime`，密码 `change-me`。这个密码是公开的默认值，
> 登录后请立即在 `/web/` 面板里修改；仍在用默认密码时，首页和面板都会提示。
> 默认账号只在数据库还没有用户时创建，升级已有部署不会改动现有账号。

媒体目录挂到容器内 `/strm` 即可，LiMe 会按 `/strm` 下的一级子目录
（电影 / 剧集 / 动漫 …）自动建库并推断类型，不需要写
`LIME_LIBRARIES` 或 `LIME_LIBRARY_ROOTS`。

> 多个媒体目录：每块盘挂到自己的顶层路径，名字随意（`/资料库`、`/动画库`…），
> **不要挂到只读的 `/strm` 子目录下**——Docker 无法在只读挂载里创建挂载点，
> 容器会直接启动失败（`read-only file system`）。
> 自动探测只认 `/strm`、`/media`；自定义挂载点启动后在 `/web/` 的媒体库管理里
> 直接添加即可，目录选择器可以一直退到根目录，也能手动输入路径。想零配置建库，
> 再写 `LIME_LIBRARIES: "媒体库|/strm,/资料库,/动画库|mixed"`。
> 一个库可以挂多个互不包含的目录。

```bash
docker compose up -d
```

也可以直接下载模板：

```bash
curl -fsSLO https://raw.githubusercontent.com/Anboyyt/LiMe/main/docker-compose.standard.yml
mv docker-compose.standard.yml docker-compose.yml
```

### 方式二：docker run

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

### 方式三：从源码构建

```bash
git clone https://github.com/Anboyyt/LiMe.git
cd LiMe
LIME_VERSION=$(git describe --tags --always --dirty) \
  docker compose -f docker-compose.yml -f docker-compose.build.yml up -d --build
```

本地构建必须显式传 `LIME_VERSION`（不传会报错），产物标签是
`lixxh/lime:local`，不会覆盖 `latest`；正式镜像由 CI 发布。

打开 `http://<服务器IP>:886` 就是媒体界面，用首次启动自动创建的账号登录；
运维面板在 `http://<服务器IP>:886/web/`。

> 首次启动会自动扫描建好的媒体库。扫描大库时建议设置
> `LIME_SCAN_ON_START=false`，启动后在面板里手动触发。

## 客户端兼容

| 客户端 | 状态 | 说明 |
|---|---|---|
| **SenPlayer** | ✅ 最佳 | 实际按它的请求行为做过针对性适配，片源切换 / 续播 / 字幕最完整 |
| VidHub | ✅ | 多版本列表、进度上报正常 |
| 爆米花（Filmly） | ✅ | 登录 / 浏览 / 播放正常 |
| Infuse | ✅ | 兼容性好，可作对照组 |
| Jellyfin 官方 Android / Android TV | ⚠️ 基础可用 | 浏览 / 播放 / 续播正常；服务端报 12.0.0，片头跳过按钮可显示 |
| Flow（Android TV） | ✅ | 0.10.4 起最低要求 Jellyfin 12.0.0；服务端报 12.0.0 后可正常连接 |
| jellyfin-web | ❌ | 浏览器播不了 mkv / H.265，服务端不转码，属架构固有边界 |

已针对性补齐的兼容点：

- API 路径首段大小写不敏感：`/emby/videos/{id}/stream.mkv` 与 `/Videos/...` 等价
- `/Items/Counts`、`/Items/Filters`、`/Items/{id}/Similar`、`/Studios`
- 演员：`/Persons`、`/Persons/{name|id}`、`/Items?PersonIds=` 反查；
  `/Items/{personId}` 也能返回 Person 条目，点演员可直接跳详情
- Emby 别名 `/People`、`/People/{name|id}`；搜索联想 `/Search/Hints`（含人物 hint），
  `/Items?IncludeItemTypes=Person` 返回演员列表
- 演员搜索兜底（面板「搜索」，默认开）：搜索词精确等于演员名时，把该演员的作品一并返回，
  给爆米花 / Infuse 这类没有人物搜索入口的客户端用；觉得重复可以关掉
- 「移除观看记录」：`POST|DELETE /Users/{id}/Items/{itemId}/HideFromResume`，
  SenPlayer / VidHub / Hills / Filmly / Yamby 可用；只隐藏，不清进度，重新播放自动恢复
- `/MediaSegments/{id}`、`/Items/{id}/ThemeMedia|ThemeSongs|ThemeVideos|LocalTrailers|SpecialFeatures`
- `/DisplayPreferences/{id}`、`/System/Ping`、`/Plugins`、`/Devices`
- `/api/danmu/{id}/raw` 返回空数组，避免弹幕插件报错
- 用户头像 `Images/Primary` 不强制 token（返回 LiMe logo）
- `POST /Items/{id}` 返回 204，避免客户端因 405 反复重试
- 外挂字幕走 `/Videos/{id}/{sourceId}/Subtitles/{index}/Stream.{format}`

## Web 界面

`/` 是自带的原生媒体界面，参考 Pelagica 的布局自己实现，**没有前端框架**：

- 首页：随机背景 + 继续观看 + 最近添加
- 媒体库：海报网格、按名称/年份/最近添加/最新一集排序、分页
- 详情：海报/背景、简介、类型、演员、季与单集（单集封面继承剧集海报）、片源直链、外挂字幕、标记已看/收藏
- 管理员可在详情页「手动识别」：搜索 TMDB、选结果或直接填 ID，自动改绑并重新刮削
- **相似推荐**：按「类型交集 + 同演员 + 评分 + 年份」打分，电影只推电影、剧集只推剧集
- **抽片机 / 盲盒**：按类型/媒体库/分类/年份/评分随机抽一部，老虎机式海报滚动；盲盒模式先看海报再看片名，自动避开最近抽过的 20 部
- **追剧日历**：收藏的剧集 + 看过至少一集的剧集自动列出下一集播出时间（TMDB 数据，12 小时节流刷新），新到货一集在近两周内高亮提醒；支持导出 `.ics` 订阅到手机日历（`/web/api/calendar.ics?api_key=<token>`）
- **观影年报**：年度观看时长、天数、看完数、最长连看、全年热力图、24 小时时段分布、类型/年代口味、看得最多的片子与六枚徽章；数据从 v1.25 起按进度上报逐次累计，可一键导出 1080×1920 海报 PNG
- **AI 找片**：运维面板「设置 → AI 找片」配置任意 OpenAI 兼容接口（接口地址 / Key / 模型，Key 不回显）；独立 `#/ai` 页面（首页「玩法」区也会出现入口）把一句话需求解析成类型、年份、评分、演员等条件再查本地库，类型名按当前用户可访问片库自动对齐；未配置或调用失败不影响普通搜索
- **分享卡片**：详情页「分享」生成带 HMAC 签名的公开只读链接 `/share/<id>?k=...`，含 OG / Twitter 元信息与海报，聊天软件里直接出预览卡片；不需要登录，也不暴露接口数据
- **一起看**：详情页「一起看」创建房间（5 位房间号），其他人打开 `#/together/<房间号>` 加入；主持人播放 / 暂停 / 拖动进度实时同步给所有人，带房间聊天；网页播放器支持 mp4 / webm，其它格式仍可聊天与同步（视频用官方客户端看）
- **PWA**：支持「添加到主屏幕」以独立应用形态打开（`/manifest.webmanifest` + `/sw.js`），Service Worker 不做离线缓存，发版即更新
- 搜索、登录、退出；播放时自动上报进度，能接上续播
- 亮/暗主题可切换，配色取自 LiMe logo；字体和图标全部本地，不依赖外网 CDN
- 详情页可直接唤起本地播放器（PotPlayer 等），见[本地播放器唤起](#本地播放器唤起)
- 整个前端约 60KB（未压缩，JS + CSS），不会出现完整 SPA 那种浏览器内存暴涨

> 浏览器仍然播不了 mkv / H.265（服务端不转码）；mp4/webm 可以直接播，
> 其他容器会复制直链，交给 VLC / 官方客户端。
>
> `/socket` WebSocket 握手保留，官方客户端会连。

## 片头片尾

`GET /MediaSegments/{itemId}` 返回 Jellyfin 10.10 的
`QueryResult<MediaSegmentDto>`（支持 `includeSegmentTypes` 过滤），
片段类型为 `Intro / Outro / Recap / Preview / Commercial`。
数据按**单集**存储，同一部剧不同集各有各的起点和终点。

两种识别方式，可以叠加使用：

**1. 章节（默认开启）**

`ffprobe -show_chapters` 和轨道探测走同一次请求，**没有额外流量**，
实测 1–2 秒/集。按章节名匹配：

- 片头：`Intro` / `Opening Credits` / `片头`
- 片尾：`Credits` / `End Credits` / `片尾`
- 其他：`Recap` / `Preview`
- 普通 `Chapter 01` / `Scene 1` 不做猜测

时长做了上下限约束（Intro 5 秒–15 分钟、Outro 5 秒–20 分钟），
避免把几分钟的正片误判成片头。章节大概覆盖 60% 的片尾、20% 的片头，
其余靠音频指纹。

**2. 音频指纹（无章节的剧）**

把每集开头/结尾的音频转成 0.5 秒 RMS 包络，同季多集两两做互相关，
找出重复出现的连续片段。不依赖章节名，也不需要人工规则。
同一时间只跑一季，避免打满 NAS 的 CPU 和网盘带宽。

**触发时机**

- 新入库条目立即探测并提取（不依赖后续整轮扫描）
- 单集播放进度达到 `LIME_SEGMENT_AUTO_AFTER`（默认 **10 分钟**，`0` 关闭）时
  自动补齐整部剧；10 / 20 分钟各检查一次。
  同一部剧 12 小时内只预热一次
- 新集章节为空时，自动补跑本季音频指纹；只采样 6 集没找到时会自动用整季重试
- 最近 14 天看到 10 分钟以上的剧，整季都没有片头片尾时会在预热时间窗内
  自动跑指纹回填；一次只跑一季，失败的季 7 天内不重复扫
- 老剧不会主动回填，等单集看到 `LIME_SEGMENT_AUTO_AFTER` 后再按剧补齐
- 季中换 OP/ED：新片段只要有两集共享即可识别；只有单伙伴时，
  匹配长度 ≥60 秒且相关度足够高也接受
- 已经识别出片尾的集，后续还会补上缺的片头，不会因为「已有片段」整集跳过
- **按媒体库规则**：系统设置 → 播放 → 片头片尾 → 「按媒体库规则」
  - 自动提取：跟随全局 / 开启 / 关闭
  - 片头/片尾模式：自动 / 固定 / 关闭
  - 自动模式支持四个边界偏移；固定模式支持固定片头开始/结束、固定片尾最后 N 秒
  - 规则只影响新提取和返回结果，不删除已有片段；手动标记始终优先
- 手动标记过空结果的条目不会再自动分析，可用下面的 reset 接口重跑
- 手动触发（管理员）：
  - `POST /web/api/segments/scan?seriesId=&limit=` 按剧补齐
  - `POST /web/api/segments/scan?itemIds=a,b` 定点补条目
  - `POST /web/api/segments/fingerprint?seriesId=&season=` 跑本季指纹
  - `POST /web/api/segments` 手动写入片段（`ItemId` + `Segments[]`，会标记为手动来源）
  - `POST /web/api/segments/reset?itemId=` 清掉片段和分析状态后重新排队

> 官方客户端播放器里的「跳过片头」按钮依赖服务端版本号 ≥ 10.10。
> LiMe 上报 12.0.0（Flow 等 SDK 1.9+ 客户端要求 ≥12.0.0），接口返回 `MediaSegments` 后按钮即可显示。

## 媒体库管理

`/web/` → **媒体库管理** 用类似 Emby 的弹窗添加、编辑、扫描和删除媒体库：

- 点「+ 添加媒体库」弹出表单：先选内容类型（电影 / 剧集 / 混合 / 自动识别），
  填名称后点「+ 添加文件夹」；目录浏览器会直接列出容器内已挂载的文件夹（bind mount），
  支持面包屑逐级进入子目录，也可以手动输入路径（如 `/资料库`）；
  重复添加或与已有文件夹重叠（包含父子目录）的文件夹会提示并拒绝；支持「选择并继续」
  连续添加多个文件夹，当前目录没有视频文件时会给出提示，编辑时首个路径失效会自动回到默认目录
- 「高级设置」折叠区里每一项都可选择「跟随全局（当前：…）」或单独覆盖：海报语言
  （原语言 / 无字优先 / 指定语言，最多 3 个按顺序回退，19 种语言）、元数据语言、
  自动刮削、单集封面策略、封面样式、实时监控、合集折叠、默认剧集视图；标题旁显示
  「已单独覆盖 N 项」，可一键「全部恢复跟随全局」
- 编辑弹窗会显示当前生效摘要，并可一键「补全缺失」（只补缺简介 / 海报 / 背景图 /
  类型 / 评分的条目）、「重下本库海报」（只替换 TMDB 海报，手动上传的封面不会动）
  或「重新刮削本库」（不受单库自动刮削开关限制）；改语言保存后会提示并可立即重刮
- 列表每行显示该库生效设置（单独覆盖的项高亮）、最近一次扫描时间 / 条数 / 错误，
  扫描中显示「扫描中…」并禁用扫描按钮；路径过长自动截断并悬停显示完整路径
- 新目录要先在 `docker-compose.yml` 的 `volumes` 里挂载，再回来添加；
  新增库只扫描这个库，不会全量重扫
- 删除库会级联删除库内条目和播放记录，面板会二次确认
- 库封面自动生成，见下节；还没刮削时生成渐变 + LiMe logo 封面，刮出真实海报后自动替换
- 首次启动时按 `/strm`、`/media` 一级子目录自动建库（也可用 `LIME_LIBRARIES`
  显式指定，支持一个库多个路径）；自定义挂载点不会被自动探测，必须显式配置。
  之后以数据库为准，环境变量不会覆盖面板里的改名/删除

### 库封面

默认样式是「斜角海报墙」：取库内最新 9 张海报排成三列、整体旋转，
左侧是库名 + 英文副标题，背景用该库配置的颜色。样式可切到
「简约模糊」（最新一张海报模糊压暗）或「库内最新海报」（原图）。

- 标题 / 副标题 / 背景色内置了 lime-cover 的 `title_config`：电影类 `MOVIES`、
  剧集 `TV SHOWS`、动漫 `ANIME`、综艺 `VARIETY`、纪录片 `DOCUMENTARY` 等；
  可用 `settings.library_cover_titles` 覆盖（JSON，键是库名，
  值形如 `{"subtitle":"MOVIES","color":"#2E344A"}`）
- 有自定义封面（例如 lime-cover 上传的 GIF）时优先用自定义封面；
  面板点「改用自动封面」会把 `*-custom.*` 改名成 `*.bak` 备份（不删除），
  再回落到自动生成
- 生成结果缓存在 `data/library-images/<库ID>-collage-<签名>.jpg`，
  条目或标题配置变化会换签名重建

### 快速入库（增量扫描）

扫描器默认全量遍历。传 `mode=fast` 或走 PanSave 入库通知时，会先读
`media_sources.strm_mtime/strm_size`，遍历中 `lstat` 比对，未变化的 `.strm`
直接跳过，只解析和写库新增/修改的文件。

- `POST /Library/Refresh?mode=fast`：全库增量
- `POST /Library/Media/Updated`：接收 Emby/Jellyfin 格式的
  `{"Updates":[{"Path":"...","UpdateType":"Created"}]}`，按路径匹配到库后只增量扫该库
- 匹配不到库时退化为全库增量
- 快速模式不清理已删除文件，删除交给全量扫描，避免误删
- 老库第一次快速扫描会把 `strm_mtime` 补齐（此时看起来是全量重建），之后才生效
- `LIME_REALTIME_MONITOR=true` 时还会递归监听库目录：PanSave 写完新 `.strm`
  就立即增量解析，解析完自动补一轮刮削。这条链路不依赖 PanSave 的入库通知，
  相当于 Emby 媒体库的「实时监控」
- 新入库条目会走精准刮削（只刮受影响的电影/季/单集），不用等整轮批量刮削结束
- 实时监控也会同步删除/改名：文件或整个目录消失后清理对应片源，空季/空剧集
  一并移除；扫描进行中的事件会攒到扫描结束后再处理，不会丢
- **启动对账**：容器停机期间收不到 inotify 事件，启动后会对每个库做一次
  「磁盘 `.strm` ↔ 数据库片源」比对，把停机期间的增删补齐。库根目录不存在时
  （媒体盘没挂上）直接跳过，不会误清库；`LIME_REALTIME_RECONCILE=false` 可关闭
- 库路径的父目录也会被监听：库目录在运行时被整体删除、改名或重建都能感知
- 只有**已配置库路径内部**的目录会被自动发现。在库路径的上一级（例如库是
  `/strm/电影/欧美电影`，而在 `/strm/电影` 下新建 `新分类`）不会自动入库，
  需要把该目录加进媒体库路径，或把库路径改成上一级
- 扫描进度分母改用库内已有片源数，不再为了显示百分比先遍历一遍整个库

## 健康检查

- `GET /health`：进程级，返回版本，只要 HTTP 端口活着就 200
- `GET /health/deep`：查一次数据库（`SELECT 1`，2 秒上限），数据库卡住时返回 503；
  同时带 uptime、goroutine 数、内存（alloc/sys，5 秒内复用缓存，不重复触发 STW）
  和数据库延迟，排查时直接看这一条

容器 healthcheck 建议用 `/health/deep`：

```yaml
healthcheck:
  test: ["CMD", "wget", "-qO-", "http://127.0.0.1:886/health/deep"]
  interval: 30s
  timeout: 5s
  retries: 3
  start_period: 120s   # 大库首次启动留足时间
```

## 运维面板

`/web/` 是一个内嵌的轻量运维页（纯静态，无前端框架），**仅管理员可进**：

- 概览：媒体库 / 条目 / 在播 / 待处理 / 磁盘五张卡；正在播放带进度条和「停止」；
  底部一行健康信息（DB 延迟、goroutine、内存、运行时长）；媒体库明细默认折叠；
  常用操作（备份 / 清理图片 / 扫描 / 刮削）放在一屏内
- **顶栏告警**：磁盘不足、DB 慢、扫描或刮削失败时显示红点，点开看原因
- **版本检查**：系统页显示最新 tag，有新版本会提示（每 6 小时查一次）
- **日志过滤**：按级别和关键词筛选，纯前端过滤 300 条缓存
- **待处理**：没 TMDB ID / 刮削失败 / 缺图 / 重复条目，支持打开详情识别、单条或批量重试
- 媒体库：浏览、按类型筛选、按刮削状态筛选、按标题搜索、分页加载
- 条目详情：元数据、播放状态、片源列表、**复制直链**、标记已看/收藏；
  电影 / 剧集有「更换封面」入口（同「封面管理」弹窗）
- **封面管理**：列出已自定义封面的电影 / 剧集，也可搜索任意条目后上传竖版封面、
  背景图，或按 TMDB 恢复默认（`GET /web/api/covers` 等接口）
- 会话：当前播放设备与进度（30 分钟不上屏、24 小时清理）
- 播放记录：最近 7 天的播放历史（`GET /web/api/playback-history`）
- 用户：新建/删除、改名、重置密码、禁用、按库授权、并发上限、播放/下载开关、
  设备列表与一键下线（吊销该设备凭据）、权限预设（小孩 / 家人 / 访客）、
  允许播放时段（星期 + 起止时间，支持跨夜）、登录流水（IP / 客户端 / 成功失败）
- **访问控制**：按国家/省份白名单或黑名单、IP/CIDR 清单限制访问，
  保存即时生效；地理库可在面板里一键下载
- 刮削失败：按接口错误 / 404 / 海报 / 背景图分类，支持 CSV 导出
- 通知：Telegram 播放通知配置 + 测试消息
- 系统：按「常规 / 刮削与图片 / 播放 / 高级」分组，包含服务器信息、扫描与实时监控、
  定时任务、最近任务历史、TMDB 与图片尺寸、单集封面、卡顿阈值、图片清理、运行诊断；
  「语言与海报」面板可设置全局元数据语言与默认海报语言（原语言 / 无字优先 /
  指定语言 3 级回退），单库覆盖在媒体库编辑弹窗的「高级设置」里
- **播放设置**：起播加速（跟跳 / DirectStreamUrl 三态）、播放端点鉴权、多人同播
  （模式 + 反代入口 + 反代域名），保存即时生效，不用改 compose 或重启
- **运行日志**：同时写 stdout 和 `/data/logs/lime.log`（按大小轮转），进程重启后仍保留；
  面板可看最近 5000 条、按级别/功能筛选、临时开启 DEBUG 诊断模式；
  一键下载诊断包 `.zip`（日志 + 脱敏配置 + 任务状态/历史），用户排障只需发一个文件
- 片头片尾：展示每集片段、触发提取、跑本季音频指纹
- 一键触发全量扫描 / 增量扫描 / 刮削 / 海报与背景图回填

> 面板**不承担播放**：服务端不转码，浏览器打不开 mkv / H.265。
> 「复制直链」拿到的 302 地址交给 VLC / PotPlayer / 官方客户端用。
> 页面上的「浏览器播放」只对 mp4/webm 这类容器有意义。

### 无密码登录（可选，仅 IPv4 局域网）

面板 → 用户 → 详情 → 权限里可以给单个**非管理员**账号开启「允许无密码登录」：

- 默认关闭，不开启的账号仍然必须密码登录
- 开启后该账号无需密码即可登录，但**只允许 IPv4 私有网段**：
  `10/8`、`172.16/12`、`192.168/16`、`127/8`
- 公网、所有 IPv6 来源一律拒绝；该账号的 token 也只能在上述 IPv4 内网使用
- 管理员账号不能开启；无密码账号也不能提升为管理员
- 关闭时必须设置新密码，旧登录立即失效
- `/` 媒体界面密码框可以直接留空；`/web/` 运维面板仍只允许管理员

## 访问控制

运维面板 `/web/` → 用户页顶部的「访问控制」，可以按国家、省份或 IP 限制谁能访问：

| 项 | 说明 |
|---|---|
| 启用 | 总开关，关闭时全部放行 |
| 模式 | 白名单（只允许列表内）/ 黑名单（拒绝列表内） |
| 国家 / 省份 | 省份按行政简称匹配，如「广东」「内蒙古」；留空表示不限省份 |
| IP 白名单 / 黑名单 | 支持单 IP 和 CIDR，一行一条；**白名单优先** |
| 内网放行 | 局域网与回环地址直接通过 |
| 管理员不受限 | 带有效管理员 token 的请求直接通过，防止把自己锁在门外 |
| 查不到归属地时 | 内网、保留段或缺少 IPv6 库时，选择放行还是拒绝 |

保存前面板会先用新规则预演一次当前请求，如果结果是被拒绝会先弹窗确认。
面板里还有「把当前 IP 加入白名单」按钮。

**省份判定需要离线地理库**（ip2region），不随镜像打包：

- 面板「地理库」一栏点「下载 / 更新」，从 GitHub 拉 `ip2region_v4.xdb`（约 11MB）
  和 `ip2region_v6.xdb`（约 37MB）到 `<数据目录>/geoip/`，完成后自动加载
- 也可以自己把文件放进这个目录，重启生效；路径可用 `LIME_GEOIP_DIR` 指定
- 只装了 v4 时 IPv6 地址查不到归属地，按「查不到归属地时」的策略处理

**边界**：LiMe 的播放是 302 到网盘 CDN，客户端拿到直链后不再经过服务端。
所以访问控制管的是登录、列表、`PlaybackInfo` 和 `Stream` 重定向，
**已经开始播放的会话不会因为换 IP 被中断**。这是准入控制，不是播放中防盗链。

**信任边界**：只有连接来自内网（说明前面有 cloudflared / nginx 反代）时才采信
`CF-Connecting-IP`、`X-Real-IP`、`X-Forwarded-For`；公网直连一律用连接地址，
避免伪造请求头绕过地域限制。

## 播放通知与卡顿监控

Telegram 播放通知（开始 / 暂停 / 继续 / 停止 / 卡顿）支持配图：
优先用 **16:9 背景图**，没有背景图时退回竖版海报；图片在后台缩放到最长边
1280 再上传，不阻塞客户端的进度上报。

卡顿判定只看客户端自己的进度心跳：服务端只发 302 看不到 CDN 字节，
但真正卡住时上报位置会停住。未暂停且位置超过阈值（默认 2 分钟）没有前进
就推一条告警，包含用户、设备、片名、进度和当前片源；暂停、拖动、正常前进
都会重置计时，同一会话默认 10 分钟内不重复告警。阈值和冷却时间可在
「系统 → 播放 → 卡顿告警」里调整，不用改环境变量重启。

暂停、切后台或系统挂起时客户端会停止上报，超过 60 秒的静默会按暂停处理；
之前明确上报过 `IsPaused=true` 的，后续心跳即使没带暂停标记也不会误报。

每次卡顿会落到 `playback_stalls` 表（用户、设备、条目、片源、位置、时长），
方便后面按片子/片源统计。管理员接口：

```
GET /web/api/stalls?days=7&limit=200
```

> 只覆盖「位置完全不动」的硬卡顿；网络抖动导致进度变慢但仍在前进的情况
> 目前不告警，避免误报。

## 入库通知

新 `.strm` 写入后不会立刻发消息，而是等刮削补上海报 / 演员 / TMDB 后再推送：

- 同一部剧同一季的多集合并成一条，例如 `S02 E01-E10`
- 电影逐部单独通知，方便确认哪一部已经整理入库
- 优先用 16:9 背景图，没有则退回竖版海报
- 大量入库（默认超过 200 条）只发一条汇总，避免初始扫描刷屏；
  配了出站 Webhook 时会改为逐条发送 `library.new`（每轮最多 200 条，
  剩余下一轮继续），超过 5000 条则仍只发汇总
- 通知失败不会丢：发送成功后才标记 `notified_at`，下次继续重试
- 只开 Webhook 时不等刮削、也不吃 3 分钟延迟，入库后约 30 秒内就会推送
- Bot 可以复用播放通知，也可以单独配置 Token / Chat ID / 代理

面板路径：`/web/` → 通知 → Telegram 入库通知。

## Webhook

**出站**：把播放（`start/pause/resume/stop/stall`）、健康告警、入库（`ingest`）、
扫描完成（`scan_done`）作为 JSON POST 到自定义地址。

- payload 兼容 Emby/Jellyfin Webhook：顶层 `Title` / `Date` / `Event`
  （`playback.start`、`library.new` 等）/ `Item` / `User` / `Server`，
  同时带 `NotificationType`
- 头部：`X-LiMe-Event`、`X-LiMe-Delivery`（同一次投递的重试共用一个 ID，可用于去重）、
  `User-Agent: LiMe/<version>`；配置密钥后附带
  `X-LiMe-Signature: sha256=HMAC-SHA256(secret, body)`（兼容旧接收方），
  以及 `X-LiMe-Timestamp`、`X-LiMe-Nonce` +
  `X-LiMe-Signature-V2: sha256=HMAC-SHA256(secret, timestamp + "." + nonce + "." + body)`
- 异步队列发送，4 个 worker；网络错误/5xx/408/429 最多重试 3 次
  （1s / 2s），4xx 不重试；不跟随重定向，不阻塞播放请求
- 入库事件会等投递成功后再标记已通知，接收方暂时不可用时自动留到下一轮
- 面板「发送测试」会显示接收方返回的 HTTP 状态码和响应体
- 面板路径：`/web/` → 通知 → Webhook（出站），默认折叠；HMAC 密钥在「高级」里

**入站**：给 PanSave、mdc_ng 这类不能带 Jellyfin 鉴权的系统回调：

```http
POST /api/webhook/ingest?token=<面板生成的 token>
Content-Type: application/json

{"Updates":[{"Path":"/strm/电影/..."}]}
```

也接受 `{"paths":["..."]}`。token 在面板「入库 Webhook（入站）」里生成/轮换，
旧 token 立即失效。token 可以放在 URL 参数、`X-LiMe-Token` 头或
`Authorization: Bearer <token>`；公网环境建议用头部，避免 token 进访问日志。
单次最多 5000 条路径；回调会先排队再由单个 worker 顺序刷新（队列上限 5 万条），
既不会并发抢 SQLite 写锁，也不会因为忙就把更新丢掉。连续输错 token 超过
20 次/分钟会暂时返回 429。带 `api_key` 的系统也可以直接用 Emby 的
`POST /Library/Media/Updated`，效果相同。

## mdc_ng 对接

mdc_ng 需要一个 Emby/Jellyfin 地址、API Key 和 `userId`：

1. 面板 → API Key：生成时填「归属用户 ID」，或用管理员 Key（留空）
2. 用户 ID 在面板 → 用户 → 用户名下方「复制 ID」
3. 把地址填 `http://<NAS>:886`，Key 填生成的 `api_key`

`GET /Persons?userId=` 现在会按该用户可见的媒体库过滤演员——给 mdc_ng
配一个只允许 AV 库的普通用户和它的 Key，就只刮该库的演员，不会把全库
演员都拉进来。

### 本地视频库与演员头像

- LiMe 除了 `.strm`，也会索引本地视频（`.mp4/.mkv/.avi/.ts` 等）；
  播放时 `/Videos/{id}/stream` 按 Range 直接读文件，不转码
- 本地目录里的 `.nfo`、`poster.jpg`、`fanart.jpg` 会被直接使用；
  NFO 的 `runtime` 支持 `01:25:24` 这种 mdc 格式
- 演员头像写回：`POST|PUT /Items/{personId}/Images/Primary` 或
  `/Persons/{name}/Images/Primary`，头像存到 `data/persons/<id>.jpg`
- 封面生成器（LimeCine 等）写回合集封面：`POST|PUT /Items/collections/Images/Primary`
  给「合集」视图换封面，`POST|PUT /Items/{合集ID}/Images/Primary|Backdrop` 给单个
  合集换封面（图存 `data/collection-images/` 并加锁，TMDB 回填不再覆盖）；删除用
  `DELETE /Items/{id}/Images/{type}` 回落到自动封面/成员图
- mdc_ng 建议：Emby 地址填 LiMe，API Key 用**管理员** Key，
  用户 ID 填只授权该 AV 库的普通用户；这样演员列表按库收窄，
  头像写回也有权限
- 注意：rclone 网盘挂载上扫描大库会慢，建议先按演员/分类目录分批挂库

## 本地播放器唤起

媒体界面和运维面板的播放按钮可以直接拉起本机播放器，不用先复制直链：

- 片源区顶部有「本地播放器」下拉，默认 **PotPlayer**，选择存 localStorage
- 支持：PotPlayer `potplayer://`、VLC `vlc://`、MPV `mpv://`、
  IINA（macOS）`iina://weblink?url=`、Infuse `infuse://x-callback-url/play?url=`
- 后端 `GET /web/api/play-target?itemId=&sourceId=&player=` 返回
  `HttpUrl / ProtocolUrl / M3uUrl / Player / Players`；sourceId 可省略取第一个源
- `POST /web/api/play-target` 保存管理员默认播放器
- `GET /web/api/playlist.m3u?itemId=&sourceId=` 输出 m3u 作为回退

> 浏览器首次会弹「是否打开 PotPlayer」，无法绕过；协议没注册时会静默失败，
> 这时用「播放列表」或「复制直链」回退。

## 配置项

播放相关的开关（起播加速、播放鉴权、多人同播）**都可以在运维面板 `/web/` →
播放设置里改**，保存即时生效，不用动 compose；环境变量只作为初始值。
下面列出这些变量是为了说明语义和兼容旧部署。

编辑 `docker-compose.yml` 里的 `environment`，重点：

| 变量 | 说明 | 默认 |
|---|---|---|
| `LIME_SERVER_NAME` | 客户端里显示的服务器名 | `LiMe` |
| `LIME_ADMIN_USER` | 初始管理员用户名 | `Lime` |
| `LIME_ADMIN_PASSWORD` | 初始管理员密码（仅首次生效） | `change-me` |
| `LIME_HTTP_ADDR` | 监听地址 | `:886` |
| `LIME_DATA_DIR` | 数据目录（SQLite、缓存） | `./data` |
| `LIME_BACKUP_DIR` | 数据库每日快照输出目录，留空写数据目录；可指到独立挂载点 | 空 |
| `LIME_LOG_LEVEL` | 日志级别：`debug` / `info` / `warn` / `error` | `info` |
| `LIME_LOG_DIR` | 日志文件目录（写 `lime.log` 并按大小轮转） | `<数据目录>/logs` |
| `LIME_LOG_FILE_MB` | 单个日志文件大小上限；`0` 关闭文件日志 | `16` |
| `LIME_LOG_KEEP` | 轮转日志保留份数 | `5` |
| `LIME_BACKUP_KEEP` | 数据库备份保留份数（1-30） | `3` |
| `LIME_GEOIP_DIR` | ip2region 数据目录（`ip2region_v4.xdb` / `_v6.xdb`），留空用 `<数据目录>/geoip` | 空 |
| `LIME_TRUSTED_PROXIES` | 可信反向代理的 IP/CIDR 列表（逗号分隔）。只采信这些来源发来的 `CF-Connecting-IP` / `X-Forwarded-For`；留空沿用旧行为（连接来自私网即视为代理） | 空 |
| `LIME_MAX_ITEMS` | 单次列表查询最大返回条数，防大库一次性返回；客户端传 `EnableTotalRecordCount=false` 时跳过 COUNT | `20000` |
| `LIME_LIBRARIES` | 首次启动时的媒体库种子配置，见下；一个库可写多个路径（逗号分隔） | 自动按 `/strm`、`/media` 一级子目录建库 |
| `LIME_LIBRARY_ROOTS` | 显式配置时作为面板可添加路径的白名单；留空允许任意已存在的绝对路径（排除程序/数据目录） | 空（不限制） |
| `LIME_SCAN_ON_START` | 启动时是否全量扫描 | `true` |
| `LIME_SCAN_INTERVAL` | 定时重扫间隔，如 `6h`；留空关闭 | 空 |
| `LIME_SCAN_DAILY_AT` | 每天固定时间做增量扫描，格式 `HH:MM`；留空关闭 | 空 |
| `LIME_REALTIME_MONITOR` | 实时监控媒体库目录，新 `.strm` 出现即增量解析并补刮削 | `true` |
| `LIME_REALTIME_RECONCILE` | 启动时做一次磁盘与片源表的对账，补齐停机期间的增删 | `true` |
| `LIME_REWRITE_ENABLED` | 是否改写 STRM 里的地址 | `false` |
| `LIME_REWRITE_FROM` | STRM 里的原始 host | — |
| `LIME_REWRITE_LOCAL` | 局域网客户端使用的地址 | — |
| `LIME_REWRITE_PUBLIC` | 外网客户端使用的地址 | — |
| `LIME_STREAM_REQUIRE_AUTH` | 播放端点是否强制校验 token。也可在运维面板「播放设置」里改，面板值优先 | `false` |
| `LIME_INTERNAL_URL` | PanSave 反代探测用的 LiMe 上游地址。只在请求 Host 是内网地址时生效，公网域名访问会自动改用请求地址 | 空 |
| `LIME_PROXY_HOSTS` | PanSave Emby 反代的公网域名，逗号分隔（如 `ps.example.com`）。命中的请求按反代场景处理，参与 115 复制同播；内网地址不需要列 | 空 |
| `LIME_RESOLVE_REDIRECT` | 302 前先跟一跳 PanSave，把最终 CDN 地址直接给客户端。`auto`：最多等 500ms，失败/超时回退原 302，连续失败 3 次熔断 5 分钟；`true`：强制解析，失败可能返回 502；`false`：关闭。也可在运维面板「播放设置」里改，面板值优先 | `auto` |
| `LIME_MEDIA_PATH_STRM` | `MediaSources[].Path` 返回 STRM 里的原始地址（仍按 rewrite 规则改写 host），`DirectStreamUrl` 保持本服务地址。PanSave 的 Emby 反代只对 `/strm` 形状的片源路径启用 **115 复制同播**。`auto`（默认）：请求带 `X-Forwarded-Host` 且是内网地址（即从 PanSave 反代端口进来）时启用，Cloudflare 隧道等公网域名访问保持原行为；`true` / `false` 强制开关。Yamby / 爆米花仍返回相对路径 | `auto` |
| `LIME_PLAYBACK_DIRECT_URL` | PlaybackInfo / 剧集列表的 `DirectStreamUrl` 直接返回 CDN 直链。`auto`：只对 VidHub / SenPlayer / Yamby / Infuse 等会用该字段的客户端预解析；`true`：对所有客户端；`false`：关闭。需 `LIME_RESOLVE_REDIRECT` 不为 false。也可在运维面板「播放设置」里改 | `auto` |
| `LIME_YAMBY_PROXY` | Yamby 跟 302 不稳时，把它的视频流改成服务端中转；会占用 NAS 上行 | `false` |
| `LIME_STREAM_CACHE_MB` | 仅代理模式：每个片源预取的头部长度的 MB 数，`0` 关闭（尾部固定 2MB） | `0` |
| `LIME_STREAM_CACHE_MAX_MB` | 头/尾缓存总上限 | `4096` |
| `LIME_DOWNLOAD_MODE` | 客户端下载：`redirect` 直接 302 到 CDN；`proxy` 由 LiMe 中转（占 NAS 上行）；`off` 关闭下载入口 | `redirect` |
| `LIME_SQLITE_CACHE_MB` | SQLite 每个连接的页缓存（MB），8 个连接合计上限约为该值的 8 倍 | `32` |
| `LIME_SQLITE_MMAP_MB` | SQLite mmap 大小（MB），`0` 关闭 | `256` |
| `LIME_TMDB_API_KEY` | TMDB v3 API Key，留空则关闭刮削 | 空 |
| `LIME_TMDB_LANGUAGE` | 刮削语言 | `zh-CN` |
| `LIME_TMDB_PROXY` | 访问 TMDB 的 HTTP 代理（国内需要） | 空 |
| `LIME_SCRAPE_TIMEOUT` | 单次刮削的时长上限，到点正常暂停，下次继续；`0` 不限 | `6h` |
| `LIME_SCRAPE_WORKERS` | 刮削并发数（1-8） | `3` |
| `LIME_SCRAPE_RATE_MS` | 每次 TMDB 请求之间的间隔（毫秒） | `50` |
| `LIME_SEGMENT_EXTRACT` | 是否提取片头片尾 | `true` |
| `LIME_SEGMENT_SCOPE` | 存量回填范围：`active` / `favorites` / `watching` / `recent` / `all` | `active` |
| `LIME_SEGMENT_AUTO_AFTER` | 单集观看多久后自动补齐整部剧；`0` 关闭 | `10m` |
| `LIME_UPSTREAM_CONCURRENCY` | 访问 115/PanSave 的总并发硬上限（1-8） | `6` |
| `LIME_DIRECT_URL_CONCURRENCY` | 列表直链预热并发（1-6） | `4` |
| `LIME_BACKGROUND_CONCURRENCY` | 夜间后台任务并发上限（1-6） | `4` |
| `LIME_PLAYBACK_RESERVE` | 播放中给前台预留的并发 | `2` |
| `LIME_TG_BOT_TOKEN` | Telegram Bot Token（也可在面板填写，面板优先） | 空 |
| `LIME_TG_CHAT_ID` | 接收通知的 Chat ID，群组为负数 | 空 |
| `LIME_TG_PROXY` | 访问 `api.telegram.org` 的 HTTP 代理 | 空 |
| `LIME_TG_NOTIFY` | 通知总开关；留空时 token + chat id 都齐就自动开启 | 自动 |
| `LIME_TG_EVENTS` | 推送事件，逗号分隔：`start,pause,resume,stop,stall,health` | 全部 |
| `LIME_STALL_ALERT_AFTER` | 未暂停时进度多久不前进就发卡顿告警；`0` 关闭；面板设置优先 | `2m` |
| `LIME_STALL_ALERT_COOLDOWN` | 同一播放会话两次卡顿告警的最小间隔；面板设置优先 | `10m` |

> `LIME_REWRITE_LOCAL` / `LIME_REWRITE_PUBLIC` 可以只写 `host:port`，也可以带 scheme
> （如 `https://pan.example.com`）。客户端来自私有网段时用 LOCAL，公网时用 PUBLIC。
> 只改写 `LIME_REWRITE_FROM` 指定的 host，其他地址原样透传。

### 挂载 STRM 目录并配置媒体库

```yaml
volumes:
  - ./data:/data
  - /你的/PanSave输出目录:/strm:ro
environment:
  # 名称|容器内路径|类型
  # 类型可选：movies / tvshows / mixed / auto（默认 auto，按内容判断）
  LIME_LIBRARIES: "电影|/strm/Movies|movies;剧集|/strm/TV|tvshows"
```

多块盘：每块盘挂到自己的顶层路径，名字随意（`/资料库`、`/动画库`…）。
挂好后打开 `/web/` 的媒体库管理，「已挂载的文件夹」下拉里会直接列出这些目录，
选中点「添加」即可，不需要写任何环境变量（和 Emby 的操作方式一致）：

```yaml
volumes:
  - ./data:/data
  - /盘1/资源库:/strm:ro
  - /盘2/资源库:/资料库:ro
  - /盘3/资源库:/动画库:ro
  - /盘4/资源库:/纪录片库:ro
```

想让启动时零配置建库，也可以显式指定（一个库多个路径，逗号分隔）：

```yaml
environment:
  LIME_LIBRARIES: "媒体库|/strm,/资料库,/动画库,/纪录片库|mixed"
```

> 不要把盘挂到只读的 `/strm/子目录`：Docker 需要在那里创建挂载点，
> 只读文件系统会让容器启动失败。也不要占用 `/data`（数据库和缓存）或
> `/backup`（备份）这些保留路径。
> `LIME_LIBRARIES` 只在数据库还没有库时生效，之后新增的盘直接在面板里加。
> 只有显式配置 `LIME_LIBRARY_ROOTS` 时，面板可添加的路径才会被限制在白名单内。

## 播放链路

```
客户端 → GET /Items/{id}/PlaybackInfo   （拿到 MediaSource，Path 指向本服务）
      → GET /Videos/{id}/stream?static=true&MediaSourceId=...
      → 302（auto/true 时直接给 CDN 地址；false 时给 PanSave 地址）
      → 115/123 CDN（支持 Range，206）
```

`LIME_RESOLVE_REDIRECT` 设为 `false` 时，LiMe 只回 STRM 里的 PanSave 地址，
由客户端再跟一跳 PanSave 的 302。默认的 `auto` 会自动尝试服务端跟跳，
失败或超时就回退到这条路径。

- `SupportsTranscoding: false`，没有任何转码路径；客户端不支持直连编码时会直接报错，这是设计边界
- CDN 直链的签名与请求 UA 绑定，LiMe 会透传客户端 UA，否则会 403 `invalid signature`
- `RunTimeTicks = 0` 时部分客户端进度条异常，属已知限制；有 TMDB 时长后会自动回填
- 多版本默认按画质排序，客户端不指定 `MediaSourceId` 时播最高画质

### PanSave 115 复制同播（多人同时看同一部）

115 的同一条直链并发播放会 403。PanSave 的 Emby 反代支持按 `device_id` 给
第二个设备分配一份网盘副本，但它的前提是**片源的 `MediaSources[].Path` 必须是
它自己生成的 `/strm` 地址**——它会观察 Item 详情里的 `media_source_path`，
不是这个形状就当成普通外部 HTTP 源，不做副本分配。

**最省事的方式是运维面板**：`/web/` → 播放设置 →「多人同播」，选自动/强制/关闭，
反代入口和反代域名可以点最近检测到的记录直接填。保存即时生效，不用重启。

> **反代入口要填 PanSave 的 Emby 反代端口（如 1886 / 1888），不是 LiMe 自己的 886 / 888。**
> LiMe 只负责把 `DirectStreamUrl` 指过去，真正的副本分配在 PanSave 那边完成。
> 填成本机 LiMe 端口不会报错，但复制会静默失效——面板保存时会拦一次，
> 也可以点「测试」确认反代可达。
>
> 面板新增「测试公网」：填一个可带端口的公网地址（如 `https://ps.example.com:50021`），
> 会请求 `/health` 和 `/System/Info/Public`，显示是否检测到反代特征、`LocalAddress` 是否一致。
> 公网入口如果实际指向 LiMe 的 886/888 而不是 PanSave 的 1886/1888，这里会提示「反代特征：无」。

**也可以完全不管**：`LIME_MEDIA_PATH_STRM` 默认 `auto`，LiMe 检测到请求来自
内网反代（`X-Forwarded-Host` 是私有地址，即从 PanSave 的 1886/1888 端口进来）
就自动启用；客户端直连 LiMe 或走 Cloudflare 隧道（公网域名）时保持原行为。

需要固定行为时再显式写环境变量：

```yaml
environment:
  LIME_MEDIA_PATH_STRM: "true"     # 强制开启；"false" 强制关闭
  # LIME_RESOLVE_REDIRECT: "false"  # 走反代时 LiMe 的 stream 不被调用，auto 也不影响
```

如果客户端是**直连 LiMe 端口**（比如内网用 `886`，没经过 PanSave 反代），
再补一条反代入口地址，LiMe 会把播放地址引导过去，同样能分配副本：

```yaml
environment:
  LIME_INTERNAL_URL: "http://192.0.2.10:1886"   # PanSave Emby 反代端口
```

这种情况下只对私网请求生效，公网域名（Cloudflare 隧道）访问不受影响。

如果客户端是通过 **PanSave 反代的公网域名**访问（例如 `ps.example.com` 指向
1886、`part.example.com` 指向 1888），把域名列进去，公网入口也能分配副本：

```yaml
environment:
  LIME_PROXY_HOSTS: "ps.example.com"
```

内网地址靠私有网段自动识别，不用列；没列进去的公网域名（如直连 LiMe 的
`lime.example.com`）保持原来的 CDN 直连行为。

字段分工：

```
MediaSources[].Path            = http://.../strm/115/drive?...   ← 只给 PanSave 观察
MediaSources[].DirectStreamUrl = http://...:1888/Videos/.../stream ← 客户端实际播放，走反代拿副本
```

**不要把两个字段都设成 `/strm` 地址**：部分客户端（如 SenPlayer）会优先用
`Path` 播放，直接打到 PanSave 的 `/strm` 通道，那条通道不识别设备，不会分配副本，
多人播放照样 403。

局限：第二个设备首次播放时 PanSave 要真正复制一份文件，约 1–1.5 秒；
副本刚创建时 115 CDN 可能还没索引到，客户端立刻播放会收到 403，过几秒重进即可。
这段等待发生在 PanSave/115 侧，LiMe 无法干预。Yamby / 爆米花仍返回相对路径，
不参与该模式。

### 起播加速：默认 auto，不需要写环境变量

两个开关都支持三态，**不写就是 auto**：

| 值 | 行为 |
|---|---|
| `auto`（默认） | 服务端先尝试跟掉 PanSave 一跳，最多等 500ms；成功就把最终 CDN 地址交给客户端，失败/超时回退原 302。连续失败 3 次后熔断 5 分钟，全部直接走回退 |
| `true` | 强制解析。保持原有严格行为：上游 4xx/5xx 可能返回 502 |
| `false` | 关闭，客户端自己跟 PanSave 的 302 |

> 老 compose 里已经写了 `true` / `false` 的，会继续按写的值执行，不会因为升级
> 改变行为。想用 auto 的超时回退/熔断，把对应变量改成 `"auto"` 或直接删掉那行；
> 什么都不写就是 `auto`。

`LIME_PLAYBACK_DIRECT_URL` 在 auto 模式下只对会优先读 `DirectStreamUrl` 的客户端
（VidHub、SenPlayer、Yamby、Infuse 等）预解析，其它客户端保持 LiMe 地址，不会
额外等解析。显式写 `true` 才会对所有客户端生效。

```
客户端 → PlaybackInfo（DirectStreamUrl = https://xxx.115cdn.net/...mp4）
      → 直接连 CDN，跳过 LiMe 的 302
```

- 显式 `true` 时列表接口（`/Items`、`/Shows/{id}/Episodes`）也会预解析第一片源，
  最多等 600ms；auto 模式只对上述客户端做。超时保持 LiMe 地址，不影响列表可用性
- 外部访问走 Cloudflare / 反向代理时收益更明显，省掉一次公网往返
- 实现在 `internal/api/resolve_mode.go`：短超时、负缓存、熔断都在这里，任何
  一步失败都不会阻断播放

### 时长

TMDB 刮削会写回电影和单集的 `RunTimeTicks`；对升级前已刮削、时长为 0 的条目，
启动刮削时会自动补一轮（`run_time_ticks = 0` 的电影与单集）。有真实时长后，
客户端进度条和 90% 自动判定已看才能正常工作。

> 时长未知（`RunTimeTicks = 0`）时，服务端无法自动判定「看完」，
> 需要客户端显式调用 `PlayedItems` 标记；进度条百分比也要有真实时长才会返回。

**文件名解析**支持常见命名：

```
剧名.2026.S01E01.2160p.25fps.WEB-DL.SDR.H.265.8bit.AAC2.0-HHWEB.mp4
  → 剧名 / 2026 / S01E01 / 2160p / hevc / aac 2ch / mp4

电影名.2024.1080p.WEB-DL.H.264.DDP5.1.mkv
  → 电影名 / 2024 / 1080p / h264 / eac3 6ch / mkv
```

**媒体信息探测**：每个片源在首次入库 / 打开详情 / 播放 / 夜间回填时用 ffprobe 探测一次，
轨道与真实时长写入 `media_streams` / `media_sources`（`probe_status='done'`），后续一直复用。
探测成功会更新 `items.probed_at` 并计入 `DateModified` / `DateLastSaved`，客户端
（SenPlayer 等）据此刷新缓存、拉取完整轨道——否则会一直显示扫描时按文件名解析的
基础轨道（只有视频、音频各一条）。为了让首次打开就拿到完整轨道：打开详情
（`GET /Items/{id}`）对未探测片源最多同步等待 2s，`PlaybackInfo` 对本次要播的
首选片源最多等待 3s（`LIME_PROBE_SYNC_WAIT`，设 0 关闭等待）；两者只在片源首次
探测时等待一次，已探测片源直接返回。

## 刮削

服务端用目录名里的 TMDB 标记精确请求 TMDB，不做标题搜索，避免刮错片。
标记支持 `{}` / `[]` / `【】` 三种外框、大小写不限、关键字 `tmdb` 或 `tmdbid`、
连接符 `-` 或 `=`，例如 `{tmdb-123}`、`[tmdbid=123]`、`【TMDB-123】`；没有标记的目录不识别：

- 电影 → `/movie/{id}`，剧集 → `/tv/{id}`，单集 → `/tv/{id}/season/{n}`
- 写回简介、原名、首播日期、评分、类型、演员；海报/背景图/ClearLogo 下载到
  `data/images/`，由 `/Items/{id}/Images/{type}` 本地提供，不依赖外网始终可用
- 只处理 `scraped_at = 0` 的条目，重复扫描/重启不会重复请求
- **单次运行有软性时长上限**（`LIME_SCRAPE_TIMEOUT`，默认 `6h`，`0` 表示不限）。
  到点后本次正常结束，已处理的条目全部落库，面板显示「本次已达到单次运行上限，
  剩余条目下次继续」；这不是错误，不会标红，也不会把余下条目标成 TMDB 失败
- 单个条目偶发失败（网络抖动、单请求 25s 超时）只进「刮削失败」列表；
  只有连续 20 条都失败才认为 TMDB/代理整体不可用并在面板报错
- 面板里有「刮削失败」页，按接口错误 / 404 / 海报 / 背景图分类，可导出 CSV
- **海报回填**：海报为空的条目也会进回填队列并排在最前，避免「刮过但当时 TMDB 还没图」的片永远缺海报
- 头像回填并发执行，共用 50ms 全局限速；头像按需下载
- **手动识别**：目录名里的 TMDB ID 错了或没写，管理员可在详情页搜索 TMDB 改绑，
  电影重刮单条，剧集连同所有季一起重刮
- **尺寸可选**：海报和剧照的下载尺寸都能在运维面板切换；改尺寸后点「重新下载」
  按新尺寸回填，旧尺寸文件会自动清理
- **自定义封面**：在媒体界面或运维面板给电影 / 剧集换封面、背景图后条目会加锁
  （`poster_locked` / `backdrop_locked`），之后的刮削、手动识别、本地 `poster.jpg`
  重扫、海报清晰度回填与背景图回填都会跳过；剧集换图会级联到季和单集，
  单集已有自有剧照时不覆盖。面板里点「恢复默认」按 TMDB 当前尺寸重新下载并解锁，
  TMDB 没图时清空并解锁
- **单集封面策略**：默认继承剧集大海报（省空间、省请求）；也可切回 TMDB 16:9 剧照，
  支持按尺寸重下、清理旧剧照，每个单集只保留一个版本
- 年份排序以 TMDB 首映/上映日期为准，不再被目录名里的年份带偏

> 国内直连 `api.themoviedb.org` 不通时，设置 `LIME_TMDB_PROXY`
> （NAS 上 mihomo 监听 `7890`，容器里要用宿主机 IP，不能写 `127.0.0.1`）。
> API Key 建议放在 compose 同目录的 `.env`，该文件已在 `.gitignore` /
> `.dockerignore` 中排除，同步源码时也不要带过去。

## 本地元数据（NFO / 本地图片）

媒体目录里自带 `.nfo` 和图片时，**本地元数据优先**，定时 TMDB 刮削不会覆盖：

```
电影名 (2024)/movie.nfo
电影名 (2024)/poster.jpg | folder.jpg | cover.jpg | thumb.jpg
电影名 (2024)/fanart.jpg | backdrop.jpg
```

- 支持 Kodi / Emby 风格的 `movie` / `episodedetails` / `tvshow`
- 识别 title / originaltitle / plot / year / premiered / runtime / rating /
  mpaa / genre / actor / director / studio / uniqueid(tmdb)
- 图片**不复制**，数据库存 `local:/绝对路径`，图片接口限制在媒体库根目录内（防穿越）
- 扫描时应用 NFO 并写入 `scraped_at`，本地元数据是权威来源
- 管理员自定义上传的封面 / 背景图会加锁，重新扫描本地 `poster.jpg` / `fanart.jpg`
  不会覆盖；恢复默认或删除自定义后解锁，本地图片重新生效
- 只改 NFO 不会触发实时监控，需要 `POST /Library/Refresh`

> NFO 标题变化会改变条目 ID，可能撞 `media_sources(drive_id, cloud_file_id)`
> 唯一索引，需要清库重扫（见下面「多版本合并」的说明）。

## 外挂字幕

播放时按需扫描 STRM 同目录下的同名字幕，不需要重新扫描媒体库：

```
movie.strm + movie.ass
movie.strm + movie.chs.srt
movie.strm + movie.zh-CN.vtt
```

- 支持 `srt / ass / ssa / vtt`
- 自动识别 `chs / cht / eng / jpn / kor` 等语言标记，也认「中文字幕 / 简体 / 繁体」
- 在 `MediaSources[].MediaStreams` 里返回 `Type: Subtitle`、`IsExternal: true`、
  `DeliveryUrl`，客户端可以直接选字幕轨
- 详情、`PlaybackInfo` 与列表接口（含 `/Shows/{id}/Episodes`）都带外挂字幕和
  `DefaultSubtitleStreamIndex`，SenPlayer 等直接用列表条目渲染的「媒体信息」也能看到字幕轨
- 目录扫描按目录去重并缓存 60 秒；列表一页的片源分布在超过 32 个目录时（如电影库
  网格）该页不扫外挂字幕，由详情页补齐；单个片源最多返回 16 条
- 只做外挂字幕；内封字幕需要读取视频字节探测，按当前「不碰视频」架构不处理

## 多版本合并

归并规则：

- 电影：按 TMDB ID 合并，同一部片的 1080p / 2160p / HDR / DoVi 是一个条目
- 电影**没有 TMDB ID** 时：按**所在目录**合并。同一目录里的多个 `.strm`
  （`-C` 后缀、`cd1`/`cd2`、中日文标题不同）是一个条目的多个片源，
  不会再出现两张一模一样的海报卡片
- 单集：按「剧 + 季 + 集」合并，同一集的不同版本是一个条目
- **不同集不会合并**（S01E01 和 S01E02 永远是两个条目）

> 归并键变化会让条目 ID 跟着变。改版后第一次全量扫描时，旧条目会因为
> `media_sources(drive_id, cloud_file_id)` 的唯一索引挡住新片源，日志里是
> `UNIQUE constraint failed`。这种情况需要清库重扫（备份 → 删 `items`
> → `POST /Library/Refresh`）。

`PlaybackInfo` 和条目详情会返回多个 `MediaSources`，名称形如：

```
SDR · 1080p · 5.1 Mbps
SDR · 2160p · 14.1 Mbps
HDR10 · 2160p · 2.7 Mbps
HDR · 2160p · 14.4 Mbps
DV · 2160p · 14.8 Mbps
```

- 动态范围保留 `DV / HDR10+ / HDR10 / HDR / SDR`，不再把 DoVi 笼统归成 HDR
- 码率用「文件大小 ÷ 时长」估算；时长优先用片源自身，未探测时用 TMDB 时长
- 没有时长时退回显示文件大小
- `MediaSources[].Bitrate` 和视频流的 `BitRate` 同时返回给客户端

默认按**画质**排序：`4K DV > 4K HDR10+ > HDR10 > HDR > 4K SDR > 1080p`，
同一档位按文件大小（近似码率）倒序。服务端不解码、客户端直连 302，
所以客户端不指定 `MediaSourceId` 时默认播最高画质；设备播不动时可在
VidHub / SenPlayer 的版本列表里手动切低版本。媒体源 ID 不变，重扫不会影响
已有播放进度。

## 搜索

`items_fts` 用 SQLite FTS5 trigram 索引，增删改由触发器同步：

- ≥3 个字符走 FTS：实测「流浪地球」1.2ms、「蜘蛛侠」0.5ms
- 2 个字符的中文（如「三体」）仍走 `LIKE`，trigram 的固有限制

## 部署模式

两种都能用，**推荐直连**：少一跳反代，客户端直接吃 LiMe 的 302。

### 模式 A：客户端直连 LiMe（推荐）

```
客户端 → https://lime.example.com（CF Tunnel / 端口映射）
      → LiMe 886 → 302 → 115/123 CDN → 播放
```

- `LIME_RESOLVE_REDIRECT` 默认 `auto`：LiMe 在返回 302 前先跟一跳 PanSave，
  把最终 CDN 地址交给客户端；失败自动回退。PanSave 的 16868 不需要暴露到公网
- `LIME_INTERNAL_URL` 留空即可：PlaybackInfo 里的 `Path` 直接用客户端访问的域名。
  就算填了也不影响公网客户端，见下面「自动判断」
- CDN 直链的签名与请求 UA 绑定，LiMe 会透传客户端 UA，否则会 403
  `invalid signature`

### 模式 B：PanSave 反代（只有反代端口对外）

```
客户端 → https://lime.example.com（CF Tunnel）
      → PanSave 反代 1886 → LiMe 886
      → LiMe 302 → 最终 CDN
```

PanSave 反代会拿 `MediaSources[].Path` 去探测 302，这个地址必须是
**PanSave 能直接访问的上游地址**，不能是公网域名，否则会打回反代自身形成回环
（日志：`302 探测失败，透明回退`）。所以：

```yaml
LIME_INTERNAL_URL: "http://192.0.2.100:886"
# LIME_RESOLVE_REDIRECT 默认 auto，不用写；要强制严格解析再设 true
```

### `LIME_INTERNAL_URL` 是自动判断的

同一个实例可以同时服务两种客户端，不需要二选一：

- 请求的 `Host` 是内网地址（`192.168.x.x`、`localhost`、裸主机名）→ 用
  `LIME_INTERNAL_URL`
- 请求来自公网域名（经 CF Tunnel / 端口映射）→ 用请求本身的
  `scheme://host`，并优先采信 `X-Forwarded-Proto` / `X-Forwarded-Host`

所以把 `LIME_INTERNAL_URL` 配好，公网客户端走域名访问照样能播；
只想纯直连的话留空即可。

> 局域网内可以把 `LIME_RESOLVE_REDIRECT` 设为 `false`，让客户端沿 PanSave
> 自己的 302 链走；公网保持默认 `auto` 即可，失败会自动回退。

> 要启用 PanSave 的 **115 复制同播**（多人同时看同一部）时，反代入口和域名
> 直接在运维面板「播放设置 → 多人同播」里填，不需要写 `LIME_INTERNAL_URL` /
> `LIME_PROXY_HOSTS`；环境变量仍然作为兜底。详见「播放链路 → PanSave 115 复制同播」。

### Emby 兼容

所有接口都同时接受 `/emby/...` 前缀（去掉前缀后走同一套路由），该前缀下
`ProductName` 返回 `Emby Server`。PanSave 的 Emby 配置校验依赖：

- `GET /emby/System/Info`
- `GET /emby/Library/VirtualFolders/Query`
- `GET /emby/Library/SelectableMediaFolders`
- `GET /emby/Items`、`GET /emby/Users`

## 更新记录

当前版本 **v1.30.3**。

| 版本 | 内容 |
|---|---|
| v1.30.3 | 工程与依赖升级（无新迁移、无接口/前端资源变更）：① 依赖全量升级——`modernc.org/sqlite` v1.34.5→v1.64.0（连带 `modernc.org/libc` v1.80.1、`modernc.org/memory` v1.12.1 等）、`golang.org/x/crypto` v0.60.0→v0.62.0、`golang.org/x/image` v0.48.0→v0.49.0、`fsnotify` v1.9.0→v1.10.1、`go-pinyin` v0.20.0→v0.21.0、`ip2region` 更新至 2027-01-01 快照、`go-humanize` v1.1.0，`go build` / `go vet` / `go test ./...` 全量通过；② 运行时基础镜像 `alpine:3.20`→`alpine:3.25`（ffmpeg 9.1）；③ CI：`docker.yml` 新增 `pull_request` 触发（PR 只跑 test + lint，`build` 以 `event_name != 'pull_request'` 排除，避免 fork PR 登录/推送），`go test` 超时 10m→15m；④ 自测脚本 `tools/verify_m4.py` / `verify_m5.py` 支持 `LIME_USER`（默认 `Lime`）与 `LIME_BASE`（默认 `http://127.0.0.1:886`），不再写死 `admin` 与占位地址；⑤ 文档：修复 README 更新记录 v1.30.0 行重复拼接导致的表格错位，补齐目录树缺失包与 ffprobe/ffmpeg 本地依赖说明 |
| v1.30.2 | 修复片源去重后残留空壳单集导致播放器显示幽灵剧集（如「第 5 季 第 12 集」点开 PlaybackInfo 404、继续观看多出一条、剧集页显示「第 5 季 1 集」）：① `store/media.go` `upsertMediaSource` 按 `strm_path` 或 `(drive_id, cloud_file_id)` 去重顶掉旧片源的 `DELETE` 之前先查出将被顶掉的旧 `item_id`，新片源写入成功后对用于已无任何片源的旧电影 / 单集条目先迁移播放进度（`movePlaystatesWith`，同类型且同剧才迁）再删除旧条目，同条目替换或多片源条目不受影响；② `store/media_cleanup.go` `PurgeOrphanItemsInLibrary`（扫描收尾空壳清理）由只清本库无片源电影扩展为三步——清本库无片源电影 / 单集、清本库空季（无子项）、清本库空剧（无子集），不再依赖每 7 天一次的启动维护 `PurgeOrphanItems`；③ 测试：`media_source_dedupe_test.go` 新增旧条目删除与播放进度迁移、同条目替换保留、多片源保留用例；`orphan_test.go` 新增空壳单集 / 空季 / 空剧清理用例；`scanner_test.go` `TestScanFlatYearDirs` 4 集改为不同云盘 `file_id`（原先共用同一 `file_id` 会被真实去重顶掉）；无新迁移、对外接口与前端资源不变 |
| v1.30.1 | 首页 / 追剧卡性能体检与优化：① 追剧日历——`FollowedSeries` 原先对全库每部剧逐个执行两个相关子查询（生产库 7500 部剧约 950ms），改用 `playstates` 缘由触发器维护的冗余列 `item_type` / `series_id` 先取出在追剧集 ID 再回查 `items`，`/web/api/calendar` 从约 1.05s 降到约 36ms；② 合集列表——`ListCollections` 不再四表 JOIN + GROUP BY 展开全部合集与成员，改为按合集过滤后逐合集走 `item_collections` 覆盖索引计数（无库权限 / 分级过滤时不再回查 `items`，有过滤时按成员条件计数并保留管理端 `MinMembers<0` 与已看 / 未看原口径），`/Views` 约 110ms → 约 20ms，合集列表约 37ms → 约 13ms；③ 电影库合集折叠——新增 `ListCollectionIDs` + `CollectionFilter.IDs`，折叠路径先用轻量有序 ID 决定顺序与分页，仅按当前页加载合集详情与计数，电影库列表约 115ms → 约 29ms；`ListCollections` / `ListCollectionIDs` 抽出共用的 `buildCollectionQuery` 构造器；无新迁移、对外接口与前端资源不变 |
| v1.30.0 | 合集收藏能力：合集（BoxSet）不在 items 表、playstates 外键指向 items 存不下收藏，现单独支持「收藏合集」——① 迁移 `0088_collection_favorites.sql` 新增 `collection_favorites(user_id, collection_id)` 表，`store` 新增 `SetCollectionFavorite` / `CollectionFavoriteIDs`，`ListCollections` 支持 `FavoriteOnly` 与 `PlayedOnly` / `UnplayedOnly`（按成员观看状态聚合）；② 合集列表 / 详情（含 `/Items` 按库分组、`/Items/{itemId}/Collections`）的 `UserData.IsFavorite` 输出真实收藏状态；③ 播放器兼容——`/Items?IncludeItemTypes=BoxSet`（或 `ParentId=collections`）带 `IsFavorite=true` 走合集分支按收藏过滤，`/Users/{id}/FavoriteItems`、`/Items/{id}/UserData`（GET / POST）与 `POST /Users/{id}/FavoriteItems/{itemId}` 对可见合集支持收藏 / 取消，合集成员列表支持收藏 / 已看 / 未看 / 继续观看筛选，`ResumableOnly` 查合集直接返回空（不再退化成全部合集），合集写入用户数据只接受 `IsFavorite`（已看 / 未看仍 404）；④ 收藏合集目标校验与详情页一致（合集开关、隐藏、来源开关、成员数 ≥ 2、媒体库权限与家长分级）；⑤ Web UI——合集详情页新增「加入收藏 / 取消收藏」，合集卡片显示「★ 已收藏」，合集页新增「只看收藏」开关（会话内保持），「我的收藏」新增「收藏的合集」独立分区并可分页加载；静态资源 `app.css?v=48`、`app.js?v=46`（镜像构建时统一注入 `?v=<版本>`）；新增 `collection_favorites_test.go`（store + api） |
| v1.29.0 | 玩法功能与体验优化 + 收藏页合集修复：① 观影年报数据修正——新增迁移 `0087_watch_item_years.sql`（`watch_item_years` 按用户 / 年份 / 条目独立累计并回填旧数据，修复跨年观看时长重复计入），`AddWatchTime` 双写，`WatchItemStats` 按年查询并在剧集归并后按合计时长重排，`watch_items.last_at` 改取最大值；徽章「百部达成」按实际口径改为「百次达成（电影按部、剧集按集）」，往年报告的「当前连续」以年末为参照；② 追剧日历——`EpisodeExistence` 批量查询替代逐部逐集 N+1，`.ics` 按 RFC 5545 75 字节折行（不拆中文字符）并加 `X-PUBLISHED-TTL` / `REFRESH-INTERVAL:PT12H` 12 小时刷新提示，刷新轮询不再把已滚动页面拉回顶部；③ 一起看——加入房间（REST / WebSocket）与主持人换片校验媒体库权限与家长分级，房间保留最近 50 条聊天对新成员 / 重连补发（前端只保留 200 条气泡），进度位置设 24 小时上限，聊天 2 秒最多 5 条限流，断线按指数退避自动重连（最多 6 次），片源加载失败后可自动重试；④ 抽片机——随机抽样改为单条 `ORDER BY RANDOM() LIMIT n`（30 万条库实测从约 1s+/次降到 ~35ms），家长分级条件下推 SQL（`MaxRatingScore`），海报预加载补齐最终结果、支持 ESC 关闭；⑤ AI 找片——复用共享 `http.Client`，向模型注入当前用户可访问片库的真实类型名并清洗 / 丢弃不存在的类型，新增 `extractAIJSON` 严格校验模型输出为 JSON 对象（纯文本 / 截断返回 502 而不是当作无条件返回高分片），新增独立 `#/ai` 页面，首页「玩法」区在配置后显示 AI 找片卡片；⑥ 分享 / PWA / 首页——分享页补齐 `twitter:title/description/image`、`description`、`canonical`、`og:image:alt` 并加 `X-Robots-Tag: noindex, nofollow`、`Referrer-Policy: no-referrer`；manifest 增加 `id`、语言、分类与「追剧日历 / 观影年报」快捷方式；Hero 轮播预加载下一张并在悬停时暂停；年报热力图「今天」改用本地时区、海报过长口味行截断、年份下拉按 2026 起动态生成；日历「今天」兜底日期改用本地时区；⑦ 修复部分播放器收藏页返回电影合集——`/Items` 的「电影库内分组显示合集」不再作用于收藏 / 已看 / 未看 / 继续观看等按用户状态列条目的查询（即使客户端显式传 `collapseBoxSetItems=true`），收藏页只返回被收藏的条目本身；静态资源 `app.css?v=47`、`app.js?v=45`（镜像构建时统一注入 `?v=<版本>`）；新增 / 扩展 `fun_features_test.go`（store + api）与 `TestCollectionGroupedLibraryListing` |
| v1.28.1 | 杜比视界与动态范围多播放器兼容（修 Mac 端动态范围显示 HDR、手机端正常的问题）：① 探测层不再把文件名 / 编码 tag 明确的杜比视界误判成 HDR10——ffprobe 没有 DOVI 记录时保留 `VideoRange=DoVi`，新增 `internal/dovi` 解析文件名 / 版本名里的 DoVi、DV、Dolby Vision、杜比视界及 P5 / P7 / P8.1 / P8.2 / P8.4 / P10 等 profile 线索；ffprobe 的 DOVI 记录始终优先；② 存量数据自动回填——`SourcesDoViReprobe` 扩大到「被误判成 HDR10 / HLG / SDR，但文件名带杜比视界线索且 `dv_profile<=0`」的已探测片源，后台低速重探；扫描占位轨也按文件名补 DoVi 标记，杜比视界占位源优先探测，详情等待上限 2s→3s，文件名为杜比视界的片源探测失败冷却 24h→10min；③ 动态范围口径集中到 `resolveVideoRange`——无 DOVI 记录统一输出通用 `DOVI`（不再凭 PQ 误标 `DOVIWithHDR10`），`VideoDoViTitle` 至少给出 `Dolby Vision`，文件名明确写了 profile 时给出完整标题（如 `Dolby Vision Profile 8.1 (HDR10)`）；请求走 `/emby` 前缀或 Emby 客户端 UA 时 `VideoRange` 写 `DOVI`（`VideoRangeType` 仍保留细分值）；④ 运维面板「系统 → 播放」新增「杜比视界 VideoRange」选项（自动 / 全部客户端输出 DOVI，即时生效），条目详情片源行下方新增动态范围「诊断」行（库内原始字段与 Jellyfin / Emby 两种口径输出）|
| v1.28.0 | 新片刮削与起播优化：① 新片资料未补全时不再长时间不自动补全——缺图冷却对新条目（近 30 天入库或近 30 天上映 / 首播，含未上映）改为 24 小时复查（老条目仍 30 天），新片（上映 / 首播 60 天内）缺背景图 / 海报 / 简介 / 评分 / 时长 / 类型 / 演员任一即视为未补全，每次刮削都把 `scraped_at` 归零交给每日刮削重试（最长宽限 14 天），部分残缺时仍会先写入已有图片；② 列表按「最近添加内容」排序（`DateLastContentAdded` / `DateLastMediaAdded` + `DateCreated` + `SortName`）新增部分表达式索引 `idx_items_lib_last_content_sort`（迁移 0086），SenPlayer 首页并发打开多个媒体库时不再整库回表排序；③ 列表直链预热在 `MediaPathStrm` 反代模式下跳过（列表地址本来就都走 PanSave 反代），播放期间（`activity.Active()`）列表批量预热自动暂停，避免把 PanSave 对 115 STRM 串行解析的队列堵在真正的起播请求前面（详情页单条预热不受影响）|
| v1.27.0 | 媒体库管理打磨（v1.26.0 后续优化）：① 修复面板「媒体库 → 条目列表」因缺少 `TYPE_LABEL` / `fmtTicks` 导入导致的 JS 报错；② 保存单库设置时只在实时监控 / 封面样式真正变化时才重建监听或预生成封面，新建库全部跟随全局时不再发空设置请求；③ 全局实时监控改为总开关，全局关闭时单库「开启」不生效（面板只提供跟随 / 关闭并提示）；④ 已有「指定语言」海报偏好按原样回显、空位保持不选，仅切到指定语言且原来为空时补默认；⑤ 全局海报 / 背景图 / 缺图回填候选查询排除关闭「自动刮削」的库（按库手动维护不受限）；⑥ 改内容类型且库内有条目时二次确认并触发一次重扫；⑦ 路径冲突新增父子目录重叠检测（同库内也检测），API 返回 409 并带具体库名，前端同步拦截；⑧ `GET /web/api/libraries` 增加 `Scanning` / `ScanBusy` / `LastScan` / `ScrapeRunning` / `PosterRunning`，扫描器按库持久化最近一次扫描结果，列表显示「扫描中…」与上次扫描摘要并定时刷新；⑨ 新增「补全缺失」维护动作（`POST /web/api/libraries/{id}/scrape?missing=1`，只处理缺简介 / 海报 / 背景图 / 类型 / 评分的条目）与按钮运行态，改语言保存后提示并可一键重刮本库；⑩ 高级设置改为折叠区并显示已单独覆盖 N 项、一键恢复跟随全局，自动刮削文案统一，海报语言补齐 ar / id / tr / pl / nl / sv / vi 共 19 种，建库 / 改路径 / 删库同步清筛选缓存并重载实时监控，目录选择器新增「选择并继续」、无视频文件提示、失效首路径自动回退，保存防双击、关闭有改动二次确认；静态资源 `style.css?v=159`、`app.js?v=162` |
| v1.26.0 | 媒体库设置与 Emby 式添加弹窗：① 元数据语言与海报语言解耦——全局「元数据语言」（默认 `zh-CN`，`LIME_TMDB_LANGUAGE` 兜底，21 种带地区代码）控制标题 / 简介 / 演员名 / 类型名 / Logo；「默认海报语言」只作用于电影 / 剧集海报，支持「原语言」「无字优先」「指定语言（最多 3 个按顺序回退）」；TMDB 详情按库传 `language`，图片按偏好传 `include_image_language`（原语言 / 无字请求全量图片后本地按 `original_language` 挑选），回退链：目标语言 → 无字 → 原语言 → 英文 → 任意，同级按评分与宽度；背景图 / Logo / 剧照不受影响；② 单库覆盖设置（迁移 `0085_library_settings.sql`，key/value 表 + 整表内存缓存 + 删库级联失效）——元数据语言、海报语言、自动刮削、单集封面策略（剧照 / 继承剧集海报）、封面样式（`collage`/`minimal`/`latest`）、实时监控、合集折叠、默认剧集视图，空值即跟随全局；`GET /web/api/libraries` 每库返回 `Settings` 与 `Effective` 生效摘要；`PUT /web/api/libraries/{id}/settings` 校验保存；`GET /web/api/ui-config?libraryId=` 返回按库剧集视图；③ 按库维护动作——`POST /web/api/libraries/{id}/posters/refresh` 只重下本库海报（跳过手动锁定封面、与其它图片任务互斥），`POST /web/api/libraries/{id}/scrape` 重新刮削本库（不受自动刮削开关限制，记录为刮削任务）；新入库自动刮削与全量 / 每日刮削跳过关闭自动刮削的库，手动识别与失败重试不受限制；实时监控按库重建监听，封面预生成按库样式判断；④ 运维面板「媒体库管理」改为 Emby 式：常驻表单改弹窗（内容类型卡片、文件夹区、高级设置折叠区，每项提示「跟随全局（当前：…）」，编辑时显示生效摘要与维护按钮），目录浏览器带面包屑、截断提示、已选标记、重复 / 归属其它库提示，列表显示每库生效摘要与路径截断 tooltip、空状态引导；系统页新增「语言与海报」面板；静态资源 `style.css?v=158`、`app.js?v=161`、`/app/app.js?v=43`；新增 `internal/tmdb/poster_lang.go`、`internal/store/library_settings.go`、`internal/scrape/{env_settings,library_actions}.go`、`internal/api/library_settings.go` 与对应单测 |
| v1.25.1 | 修追剧日历点击进入详情页空白：前端读错日历条目字段名（`SeriesId` 写成 `SeriesID`），跳转变成 `#/item/undefined`；已修正卡片与「新到货」横幅两处跳转链接，静态资源 `/app/app.js?v=42` |
| v1.25.0 | 六个玩法功能：① 抽片机 / 盲盒——`GET /web/api/random`（按媒体库、类型、分类、年份、评分过滤，`COUNT` + 随机 `OFFSET` 等概率抽样，避开最近 20 部，不做 `ORDER BY RANDOM()` 全表排序；分级过滤兜底），首页「玩法」卡片与随机弹层（老虎机 16 帧滚动、盲盒先揭晓后看详情、再来一部）；② 追剧日历与 `.ics` 订阅——迁移 `0084_fun_features.sql` 新增 `watch_daily` / `watch_hourly` / `watch_items` / `series_air` 四张表；TMDB 剧集刮削时顺手记录 `next_episode_to_air` / `last_episode_to_air`（`tmdb.TVEpisodeAir`、`scrape.RefreshSeriesAir`）；`GET /web/api/calendar` 返回在追剧集（收藏或看过任一集）的下一集 / 最近一集，本地已有对应单集则标「已入库 / 已可看」，近两周播出的标「新到货」，缺失或超 12 小时的在后台单飞节流刷新（每次最多 30 部、2 并发、60 秒超时，前端刷新中 3 秒轮询）；`GET /web/api/calendar.ics` 输出 RFC 5545 全天事件；③ 观影年报——`saveProgress` 写库前按会话位置差累计观看时长（心跳单步最多 90 秒、停止最多 10 分钟，防拖动误计；首次标记已播记一次「看完」），`GET /web/api/report?year=` 汇总年度总时长 / 天数 / 看完数 / 最长与当前连看 / 凌晨时段 / 热力图每日数据 / 24 小时分布 / 类型与年代口味 / 看得最多的 8 部 / 六枚徽章（启程、百部达成、连看一周、夜猫子、类型收集家、追剧狂魔），前端 Canvas 导出 1080×1920 海报 PNG；④ AI 找片——设置页新增「AI 找片」面板（`ai_search_enabled` / `ai_search_base_url` / `ai_search_api_key` / `ai_search_model`，Key 掩码展示、占位符不回写、可清空，地址校验 http/https），`POST /web/api/ai/search` 用 `response_format: json_object` 解析 `keywords / type / genres / year_from / year_to / min_rating / person`，校验归一后按关键词逐个查本地库合并去重，再按年份、评分、库权限与分级过滤，按评分与年份排序最多 36 条；未配置返回 400、上游失败 502，`/web/api/ui-config` 暴露 `AISearchEnabled`；⑤ 分享卡片——`POST /web/api/share/{itemId}` 用持久化的 `share_secret` 做 HMAC-SHA256 签名生成 `/share/<id>?k=...` 公开只读页，输出 `og:title/description/url/image` 与 `twitter:card`，转义全部字段、单集无图回退剧集海报、签名常量时间比较、无效 403；⑥ 一起看——内存房间 `togetherHub`（5 位房间号、最多 16 人、4 小时空房回收），`POST /web/api/together/rooms` 建房、`GET /web/api/together/rooms/{code}` 查房、`GET /web/api/together/ws?room=&token=` 自研 WebSocket；主持人播放/暂停/拖动同步（`sync` 消息）、`resync` 单发状态、`ping/pong` 保活（80 秒读超时）、聊天清洗控制字符限 300 字，主持人离开自动移交下一位、满员拒绝、成员不能改播放状态；前端按 `updatedAt` 推算应播位置偏差超 1.5 秒才跳转，自动播放被浏览器拦截时显示点按按钮；⑦ PWA——`GET /manifest.webmanifest`（standalone、品牌图标 any/maskable）、`GET /sw.js`（`Service-Worker-Allowed: /`，仅满足可安装条件、不做离线缓存），入口页加 manifest 与 apple-touch 元信息；⑧ 首页 Hero 背景 9 秒自动轮播（`prefers-reduced-motion` 或页面隐藏时暂停）；静态资源 `/app/app.css?v=46`、`/app/app.js?v=41`、`style.css?v=157`、`app.js?v=160`；新增 `internal/store/{watch_stats,random,series_air}.go`、`internal/api/handlers_{random,calendar,report,ai,share,together,pwa}.go` 与 `fun_features_test.go`、store 侧 `fun_features_test.go` |
| v1.24.9 | 安全加固、性能优化与运维面板模块化：① 安全与稳定——统一安全响应头（CSP `script-src 'self'`、`X-Content-Type-Options: nosniff`、`X-Frame-Options: SAMEORIGIN`、`Referrer-Policy: same-origin`），运维面板内联脚本拆出 `/app/theme.js`、`/app/boot-guard.js`，内联 `onerror`/`onload` 改事件委托；`http.Server` 增加 `IdleTimeout` 90s 回收空闲连接；备份目录 0750、备份文件 0600；② 性能与并发——`/health/deep` 数据库探活改单飞（并发请求共用一次 `SELECT 1`，不再误报 503）；默认探测并发 `LIME_PROBE_WORKERS` 2→4；封面生成锁只包解码/渲染/写文件，查候选与已有文件在锁外并做双重检查；settings 表读内存缓存（写穿透、迁移结束清空）；③ context 全链路取消——store 全部查询/写入/事务/批量写入带 `ctx`（客户端断开、请求取消、停机时 SQLite 查询与写事务立即中止），API 传 `r.Context()`，扫描/探测/刮削/定时任务/备份传进程 ctx，`cmd/lime/main.go` 拆出启动辅助函数与可被 ctx 停止的周期协程；④ 运维面板工程化——6516 行单文件 `app.js` 拆为 `/web/ops/` 下 19 个 ES modules（共享可变状态收进 `core.js` 的 `rt`，入口 `app.js` 只 `import './ops/main.js'`；镜像构建给模块 URL 注入 `?v=` 保持 immutable 缓存），新增 `tools/ops-smoke/smoke.mjs` 无头浏览器冒烟（登录 + 11 个路由 + 系统标签 + 用户详情 + 日志筛选）；⑤ 媒体端与运维体验——搜索防抖 300ms、列表短期缓存、日志服务端筛选（`level`/`component`/`q`/`after`）与导出、任务面板增量更新、日志自动跟随、统一 `confirmDialog` 与设置未保存离开提示；静态资源 `style.css?v=157`、`app.js?v=159`、`/app/app.js?v=40` |
| v1.24.8 | 首次打开即完整媒体信息：`PlaybackInfo` 等待首选片源首次 ffprobe 的上限由 800ms 放宽到 3s（与默认 `LIME_PROBE_SYNC_WAIT` 一致），详情接口 `GET /Items/{id}` 对未探测片源最多同步等待 2s，探测完成后重新读取条目 / 片源 / 轨道并刷新 `DateModified` / `DateLastSaved`；两者只在片源首次探测时等待一次，已探测过的片源直接返回，不影响后续起播与翻页；修复 115 等云盘片源 ffprobe 约 1~2s 时首次详情与播放响应只有文件名解析的基础轨道、SenPlayer 等客户端缓存后不再重取的问题；新增 `item detail probe wait` 慢等待日志 |
| v1.24.7 | 自定义封面与媒体信息刷新：① 电影 / 剧集封面自定义——媒体界面详情页「更换封面」、运维面板「封面管理」页或任意条目详情均可上传竖版封面与背景图，上传即加锁（迁移 `0081_item_artwork_lock.sql` 新增 `items.poster_locked` / `backdrop_locked`），之后刮削、手动识别、本地 `poster.jpg` 重扫、海报清晰度回填、背景图回填、缺图清理都不会覆盖；剧集换图自动级联到下属季与单集（单集自有剧照、自有背景图保留）；可按 TMDB 一键「恢复默认」并解锁（仅电影 / 剧集，剧集同样级联，无图时清空并解锁）；删除自定义图会解锁并只回收已无条目/合集引用的旧图，APNG 后台转 GIF 回调校验当前路径防并发覆盖；新增管理员接口 `GET /web/api/covers`、`GET /web/api/covers/{itemId}`、`POST /web/api/covers/{itemId}/reset?kind=poster\|backdrop`，迁移 `0082_item_artwork_index.sql` 加已自定义封面局部索引；② 媒体信息刷新——探测成功写入 `items.probed_at`（迁移 `0083_item_probed_at.sql`，存量已探测条目按片源状态时间回填）并计入 `DateModified` / `DateLastSaved`，SenPlayer 等按条目修改时间缓存元数据的客户端在探测完成后能感知变化并重新拉取完整轨道，不再一直显示扫描时按文件名解析的「视频 + 音频」两条基础轨道；静态资源 `/app/app.css?v=45`、`/app/app.js?v=39`、`style.css?v=156`、`app.js?v=158` |
| v1.24.6 | 定时任务与夜间链路整体优化：① 全局独占门 `nightly.Gate` 改为 FIFO 排队（等锁任务按先后交接锁、取消自动顺延，不再插队），任务面板显示「排队中」及位次（`GateQueued`/`QueuePosition`）；② 每日刮削结束后按固定顺序串行执行「缺图回填 → 封面预生成 → 合集回填」（各自设定时间只作为「不早于」，调度器不再与刮削抢锁），缺图回填同步执行、合集回填排队启动，两者与封面都在拿到锁后才计时并写入 `task_runs`，启动维护与启动补数据也改为串行；③ 修复两个刮削空转：TMDB 没有分级的电影/剧集写入 `rating_checked_at`（30 天错峰复查，TMDB 不存在同样盖章），TMDB 季详情里找不到的本地单集写入 `episode_checked_at`（迁移 `0080_episode_checked.sql`，新剧 7 天、老剧 30 天冷却，重新匹配后清零），不再每晚重复拉取数千条；④ 探测夜间任务 `MaxRun` 改为累计实际工作时间，等锁时间不计入，进程停机时等锁可被取消；⑤ 备份新增可选 gzip 压缩（设置页开关，默认关闭，`BackupToGzip` 流式压缩、`.gz` 纳入保留份数清理）；⑥ 设置页新增调度提示（夜间链顺序与同一时刻多任务错峰建议）、封面预生成时间行，扫描文案区分全量/增量；静态资源 `style.css?v=155`、`app.js?v=156` |
| v1.24.5 | 修复电影媒体库里看不到合集：`/Items` 电影库列表支持 Emby/Jellyfin 的「电影库内分组显示合集」——Query 参数 `GroupItemsIntoCollections`（Emby，优先于旧参数）或 `CollapseBoxSetItems`（Emby 旧参数）/ `collapseBoxSetItems`（Jellyfin，参数名不区分大小写），未传参时跟随服务端开关 `collections_group_in_library`（默认开启，与 Jellyfin 12 的 `EnableGroupingMoviesIntoCollections` 默认值一致；运维面板设置页「合集」面板与合集管理「合集开关」可关闭）；开启时属于可见合集的影片在按原排序首次出现的位置折叠成 `BoxSet` 条目（同一合集只出现一次、其成员影片不再单独出现；单成员/隐藏/来源关闭/无权合集不参与；跨合集按合集排序名输出），独立影片照常显示，`TotalRecordCount` 与翻页按折叠后的列表计算，年份/演员等过滤条件命中任一成员即输出合集条目；显式 `collapseBoxSetItems=false` / `GroupItemsIntoCollections=false` / `ExcludeItemTypes=BoxSet` 时保持原始影片列表，搜索、按 ID 批取、`IncludeItemTypes=BoxSet` 合集列表与剧集库不受影响；运维面板合集开关新增「电影库内分组显示合集」，静态资源 `app.js?v=155`；新增 `TestCollectionGroupedLibraryListing` |
| v1.24.4 | 修复新条目没封面/没 TMDB 资料、每日缺图回填静默跳过：① 刮削 TMDB 详情成功但海报和简介都为空（新条目资料还没补全）时不再盖章 `scraped_at`，写库推进 `metadata_pending_since`、留到次日每日刮削自动重试（电影/剧集/季同规则，宽限期 14 天，过期按现状收下；迁移 `0079_item_metadata_pending.sql`，手动重识别会清空待定状态）；② 每日刮削结束后的缺图回填改为排队等全局锁再启动（`StartArtworkBackfillQueued`），不再因每日封面任务先排队抢锁而 `TryLock` 失败静默跳过，抢不到或停止都会打日志，缺图回填开始/结束也记录处理数量；③ 手动/面板触发整库刮削后的缺图回填同样改为排队启动并记录结果；新增 `TestStartArtworkBackfillQueuedWaitsForGate`、`TestScrapeDefersIncompleteTmdbEntry` |
| v1.24.3 | 合集优化：合集详情改用 `/collection/{id}/images` 按中文优先选海报/背景图（中文 → 无字 → 英文 → 详情默认，TMDB 图片只标 zh 不区分简繁），且先落名称/简介再下载图片、图片失败不拖住整条同步；迁移 0078 新增 `collections.details_version`（当前版本 1，存量合集自动重刷一次中文图，手动改过的名称/自定义封面锁仍保护）；新增每日自动增量回填任务 `collections`（`collection_daily_at`，默认每天 05:00，设置页可改时间或填 off 关闭，任务行显示定时与下次运行时间并可一键启停，合集总开关/自动合集开关关闭或未配 TMDB Key 时跳过）；修复按媒体库查询合集（`ParentId=<库ID>&IncludeItemTypes=BoxSet` 只返回该库内可见成员 ≥2 的合集并校验库权限，不再退化成全局合集），运维面板合集管理新增按媒体库筛选，自带 Web UI 合集页新增媒体库筛选与媒体库页「本库合集」入口；静态资源版本 `style.css?v=154`、`app.js?v=154`、`app.css?v=44`、`app.js?v=37` |
| v1.24.2 | 列表接口补外挂字幕与默认字幕索引：媒体库、最近添加、继续观看、搜索、合集及 `/Shows/{id}/Episodes` 的 `MediaSources` 现在与详情一致，返回外挂字幕轨（`IsExternal`、`DeliveryUrl`、`Index=10000+i`）和 `DefaultSubtitleStreamIndex`，修复 SenPlayer 等直接用列表条目渲染的「媒体信息」不显示外挂字幕；外挂字幕目录扫描改为按目录去重并加 60 秒 TTL 缓存（同目录多片源只读一次），列表一页片源去重后超过 32 个目录时整页跳过（电影库网格等，详情页仍完整返回），单个片源最多返回 16 条；新增 `TestShowEpisodesCarriesExternalSubtitles` / `TestListAllowsExternalSubtitlesDirBudget` / `TestFindSubtitlesCachesDirScan` |
| v1.24.1 | 卡片底部年份/集数行被裁切修复（纯 CSS/HTML 资源改动）：`.pgrid`/`.grid` 里的卡片原先用 `content-visibility: auto`，它会附带 paint containment 并把卡片内容按圆角边框裁剪，卡片尺寸取缓存时会把底部年份行（卡片左下圆角处）裁掉；containment 改挂到 `.poster`（本身已有圆角与 `overflow: hidden`），卡片本体不再裁剪标题/年份；`.card-meta` 行高与最小高度 15px→17px，仅横向裁剪（`overflow-x: clip; overflow-y: visible`，老浏览器回退 `hidden`），12px 中文字上下伸笔画不再被切；影响首页「最近添加」、详情页「相似推荐」、媒体库/合集/收藏/搜索卡片网格；静态资源版本 `app.css?v=43` |
| v1.24.0 | 合集管理单部合集死链修复：`/web/api/collections` 每行新增 `ClientVisible`（总开关/自动合集开关开启、未隐藏且成员数 ≥ 2，与客户端详情 `MinCollectionMembers=2` 口径一致）；运维面板「合集管理」中单部/空合集、已隐藏、来源开关关闭的合集名称不再链接到会 404 的客户端详情页，改为纯文本并显示「客户端不显示」徽标与原因提示，表格下方说明客户端只展示至少 2 部的合集；自带 Web UI 路由对 404 `item not found` 改为可读提示「内容不存在或未对外展示」；静态资源版本 `app.js?v=154`、`/app/app.js?v=36`；扩展合集可见性断言（`TestCollectionFeatureEndToEnd` / `TestCollectionScopeFixes`） |
| v1.23.53 | 合集封面写回（修复 LimeCine 等封面生成器给「合集」上传封面返回 404 `item not found`）：`POST\|PUT /Items/{id}/Images/{Primary\|Backdrop\|Thumb}` 与 `DELETE /Items/{id}/Images/{type}` 新增两类合集目标——「合集」视图（`/Views` 里 id=`collections` 的 CollectionFolder，图存 `data/library-images/collections-custom*`，优先于自动生成的合集视图封面，所有可见用户共用，`/Views` 与详情封面 tag 随上传变化，Thumb 与 Primary 同图）；单个合集（Jellyfin `BoxSet`，图存 `data/collection-images/`，写 `collections.poster_path` / `backdrop_path`，Thumb 走背景图字段；重新上传删旧文件，删除后清空并回落到成员图兜底）；迁移 `0077_collection_artwork_lock.sql` 给 `collections` 增加 `poster_locked` / `backdrop_locked`，客户端上传的合集封面加锁后 TMDB 回填/重刮不再覆盖（未锁定的另一字段照常补全，删除自定义图即解锁）；APNG 动态合集封面沿用先 204 再后台转 GIF 并更新路径、删除中间 PNG；新增 `TestUploadCollectionsViewImage` / `TestUploadBoxSetCollectionImage` / `TestUploadBoxSetCollectionAPNG` |
| v1.23.52 | 运维面板「合集管理」列表折叠与搜索优化：合集列表改为服务端分页（默认每页 50 个，可选 50/100/200，上一页/下一页与「第 x–y 个，共 N 个」计数），不再一次拉取并渲染全部合集；名称/拼音/TMDB ID 搜索与来源筛选改走服务端查询（搜索框回车或点「筛选」即生效，下拉来源/每页条数自动刷新，筛选与翻页后回到列表顶部；当前页被删空自动退回最后一页，新建合集后重置分页与筛选）；`/web/api/collections` 默认 `limit` 从 500 降为 50、上限 200，且只对当前页合集查询封面兜底，接口与页面响应更快；静态资源版本 `style.css?v=153`、`app.js?v=153` |
| v1.23.51 | 合集回填提速、404 死链处理与合集视图封面：合集回填电影阶段并发改为与其他批量任务一致的 `workers×2`（上限 8），可跑满 50ms/次限速（实测从约 7.5 部/秒提升到接近 20 部/秒上限，1.5 万部电影约 35 分钟→十几分钟）；TMDB 404 的电影（ID 已失效）与合集（TMDB 已删除）标记为已处理并清掉旧自动映射/记入刮削失败，不再每次重跑重复请求、进度可以归零；`/Views` 的「合集」CollectionFolder 新增与媒体库同款的自动生成封面（`/Items/collections/Images/{Primary\|Backdrop\|Thumb}`，跟随 `library_cover_style` 的 collage/minimal/latest 与封面文字设置，海报来源为可见合集、缺图用成员图兜底；受限账号按可见库与分级独立缓存封面；视图 DTO 返回 `PrimaryImageTag`/`PrimaryImageItemId`/`BackdropImageTags`）；运维面板「库封面」预览增加「合集」磁贴 |
| v1.23.50 | 合集回填入口修复：升级后从未运行过合集回填时，任务列表会省略该行导致运维面板「合集管理」页没有「开始回填」按钮可点；现在「合集回填」任务常驻显示（未运行显示「尚未运行」），概览页后台任务与合集管理页均可直接点「开始回填」，进度实时显示，可随时停止、下次续跑 |
| v1.23.49 | 电影合集（BoxSet）：迁移 0075 新增 `collections` / `item_collections` / `item_collection_checks` 三张表，合集不进 `items` 表、不改现有数据，老库升级只多三张空表；新刮削电影顺带读取 TMDB `belongs_to_collection`（零额外请求）并写入合集，存量电影无需重刮，在运维面板「合集管理」点「开始合集回填」即可（独立后台任务，可停可续，只按需补拉 `/movie/{id}` 与 `/collection/{id}`，详情与海报/背景图独立缓存）；API 层按需合成 Jellyfin `BoxSet`：`/Items?IncludeItemTypes=BoxSet`、`ParentId=collections`、`/Items/{id}`、`/Items?ParentId={合集}`、`/Items/{id}/Collections`、`/Views` 合集视图、`/Items/Counts.BoxSetCount`、`UserConfiguration.DisplayCollectionsView`，合集缺图用成员图兜底，图片走 `/Items/{id}/Images/{Primary\|Backdrop\|Thumb}`；合集可见性统一按用户库权限与分级过滤（可见成员 < 2 即隐藏）；三个开关：总开关 `collections_enabled`、TMDB 自动合集开关 `collections_auto_enabled`、单合集隐藏 `hidden`（关闭后列表/详情/视图/计数/媒体端入口同步生效）；支持手动合集：Jellyfin 写接口 `POST /Collections`、`POST\|DELETE /Collections/{id}/Items`，运维面板接口 `/web/api/collections` CRUD（自动合集成员不可手动增删、不可删除，仅可隐藏）；运维面板新增「合集管理」页（开关、回填任务、筛选、新建/编辑/隐藏/删除、按标题搜电影选成员）与「系统 → 合集」设置面板；自带 Web UI 新增合集导航、首页合集栏、`#/collections` 列表、合集详情成员网格与电影详情合集链接；静态资源版本 `app.css?v=42`、`app.js?v=35`、`style.css?v=152`、`app.js?v=152` |
| v1.23.48 | 媒体界面与运维面板视觉系统打磨（接口与响应字段无变化，纯 CSS/HTML 资源改动）：双主题对比度全面达标——亮色主题加深 `--muted #6a6153` / `--accent #5b6a37` / `--ok #42712f` / `--warn #86601c` / `--danger #a4432f`，正文与标签对比度全部 ≥ 4.5，亮色阴影改用暖褐基色消除黑晕；暗色重校表面阶梯与 `--muted #978e7c`，新增上缘受光 / 接触阴影 / 大半径扩散影令牌，海报卡、继续观看、媒体库卡与详情海报统一受光与接触影；区块标题与详情小节标题新增「左端 22px 青柠起笔、向右渐隐」发丝线签名，空态同款细线；焦点态统一为按钮/链接双环 + 输入柔环（修正旧的 2px 实心环覆盖）；首页 hero 顶栏遮罩提升为不透明单色（滚动平滑过渡）并抬高品牌 / 导航 / 搜索 / 图标 / 占位符 alpha，hero 态搜索框改深色压暗；登录页统一 372px / 26px 圆角 / 入场动效，运维面板登录光斑改为静态（移除全屏无限漂移动画）；中文信息文本下限 12px，移动端卡片标题与馆名层级修正、移动输入保持 16px，图标笔画统一 1.75，补齐播放键 / 导航开关 / 文字按钮触控命中区；弹层 z-index 统一令牌化，播放器遮罩模糊 26→18px；静态资源版本 `tokens.css?v=5`、`app.css?v=41`、`style.css?v=151` |
| v1.23.47 | TMDB 目录标记识别扩展（只做精确匹配，不影响现有库）：目录名里的 TMDB 标记从只认 `{tmdb-123}` / `{tmdbid-123}` 扩展为兼容 `{}` / `[]` / `【】` 三种外框、大小写不限、关键字 `tmdb` / `tmdbid`、连接符 `-` / `=`（共 12 种写法），标记在标题前、中、后都能正确解析标题与年份；仍只从目录名取纯数字 ID，没有标记的目录照旧不识别、不做标题猜测；目录名比较、标题目录/整季目录判定与条目归并同步兼容新写法，原有 `{tmdb-xxx}` 写法、归并结果和已入库数据不受影响；新增表驱动解析测试与模拟 NAS 目录的端到端扫描测试 |
| v1.23.46 | 媒体界面与运维面板 CSS/动效优化（接口与响应字段无变化，纯前端资源改动）：纸纹噪点层改为仅亮色主题渲染并降到顶栏/播放器/toast 之下，不再盖住视频与弹层；移除 hero/磨砂背景/大海报的常驻 `will-change`；播放器内层重复背景模糊收敛为单层，药丸标签、按钮、流信息卡、事实卡、toast、轨道箭头等去 `backdrop-filter` 改半透明纯色或实色面板（媒体页可见模糊元素从数十处降到 0，仅保留顶栏等悬浮层）；hero/详情底部渐隐遮罩由内联 SVG 湍流位移滤镜烘焙为静态 `fade-mask.png`（约 23KB），滚动不再重算遮罩；滚动视差合并为单一控制器（唯一 scroll/resize 监听、resize 缓存高度、`prefers-reduced-motion` 下停止写视差变量）；搜索框聚焦不再过渡宽度，顶部加载条改 `scaleX` 动画；平滑滚动统一在减少动态下降级；`z-index`/顶栏几何/动效时长令牌化，清理重复规则与未使用变量；登录页光斑去 90px 高斯模糊改径向渐变柔边；`100vh` 补 `dvh` 回退；静态资源版本 `tokens.css?v=4`、`app.css?v=40`、`app.js?v=34`，运维面板 `style.css?v=150`、`app.js?v=151` |
| v1.23.45 | 启动期健康检查与重 IO 任务错峰（接口与响应字段无变化）：`/health/deep` 的数据库探测改为独立 goroutine + 2 秒超时兜底（超时响应带 `db.timeout=true`），慢盘或写锁竞争时 SQLite 驱动不响应 context 取消也不会把健康检查拖到几十秒、导致容器被判 unhealthy，且同一时间只保留一个探测查询；启动期维护与补数据任务改为等增量首扫和实时监控首次加 watch 都完成后再执行，避免慢盘上三件事同时走盘；拆分扫描主流程 `scanLibrary`（原 481 行 / 圈复杂度 88）为遍历、写库、收尾三段（`scanState` / `scanApply` + `walkScanRoots` / `applyScanResults` / `finishFastScan` / `finishFullScan`），行为不变 |
| v1.23.44 | 代码质量与稳定性加固（接口与响应字段无变化）：修复 store 层与导入工具中 `rows`/`stmt` 提前返回未关闭、漏查 `rows.Err()` 的资源泄漏和静默错误隐患，`rows.Close()` 统一改为 `defer`；CI 门禁新增 `gofmt`、`go vet` 与 golangci-lint（启用 `sqlclosecheck`、`rowserrcheck`、`bodyclose`、`errorlint`、`gocritic`、`misspell`），并清理全部基线告警（死代码、错误包装、nil context 等）；把设置接口 `webSettings`（原 1077 行）与后台任务接口 `webTasksActive` / `webTaskAction`（原 481 / 333 行）按领域拆成小函数，便于维护和测试 |
| v1.23.43 | 单集/季封面与继续观看横图修复：单集没有独立剧照（默认继承剧集海报）时，DTO 的 `Primary`/`Thumb` 改用剧集背景图（16:9），竖版海报只通过 `SeriesPrimaryImageTag` 提供，修复 SenPlayer 继续观看卡片和单集列表取 `Primary` 显示竖版海报的问题；单集有自己的 TMDB 剧照时按 16:9 报 `PrimaryImageAspectRatio`（之前写死 2:3）；新增 `Thumb` 图片类型（`ImageTags.Thumb` / `ThumbImageTag` / `ThumbImageItemId` 与 `/Items/{id}/Images/Thumb` 端点），电影/剧集/单集/季的 16:9 缩略图统一走背景图；季的 DTO 继承剧集海报与背景图；自带 Web UI 的单集竖版位改用剧集海报，面板脚本版本 `app.js?v=150` |
| v1.23.42 | 杜比视界元数据回填提速：每批 100 条、间隔 30 秒，剩余旧记录约十几分钟补完；`MediaStream` 输出字段不变 |
| v1.23.41 | 杜比视界元数据回填调整：旧探测记录按 `updated_at` 最早的先重探，每批 50 条、间隔 2 分钟（启动 30 秒后开始），约 1 小时可补完线上 2400 余条旧杜比视界片源 |
| v1.23.40 | 杜比视界信息兼容修复：探测解析 ffprobe 的 DOVI configuration record（profile/level/rpu/el/bl/兼容性 ID）与 HDR10+ 标记，迁移 0074 给 `media_streams` 新增对应列；`MediaStream` 按 Jellyfin `GetVideoColorRange` 规则返回细分的 `VideoRangeType`（`DOVIWithHDR10` / `DOVIWithHDR10Plus` / `DOVIWithSDR` / `DOVIWithHLG` / `DOVIWithEL` 等）、`VideoDoViTitle`（如 `Dolby Vision Profile 8.1 (HDR10)`）、`DvProfile` 等字段，视频轨 `DisplayTitle` 改为 Jellyfin 风格的 `4K HEVC Dolby Vision Profile 8.1 (HDR10)`，修复 SenPlayer 媒体信息把杜比视界显示成 HDR 的问题；旧探测记录由后台低优先级重探回填 |
| v1.23.39 | 片源多版本标签分辨率修复：优先用文件名与 `VersionName` 里的标称分辨率，仅标称分辨率缺失时才回退探测高度。片源裁掉黑边后探测高度偏小（如 3840x1744、1920x874），之前按探测高度档位会把 2160p 标成 1080p、1080p 标成 720p，现在按片源标称分辨率显示 |
| v1.23.38 | 本地元数据剧集合并修复：兼容 `{tmdbid-xxx}` 目录标记；识别资源站整季目录（如 `Show.S02.2021.Complete...`）里的独立 Sxx，剧集根目录的 `tvshow.nfo` / 海报 / 背景图正确归属；单集 `.nfo` 与文件名里的年份不再参与剧集归并，剧集年份优先取 `tvshow.nfo` 或标题目录 `(YYYY)`，没有 TMDB ID 时同一部剧不同季不再拆成多个 Series |
| v1.23.37 | 列表、面板与探测细节优化：剧集「最近添加内容」排序新增 `items.last_episode_at`（迁移 0073 回填，`EnsureItemLastContentAdded` 触发器随单集新增/改时间/换剧/删除维护），查询直接读列，不再每次按库聚合整部剧的 Episode（国产剧 9.5 万集 SQL 28ms→6–10ms，接口 warm 39ms→25ms）；`/web/api/update-check` 改为 stale-while-revalidate（缓存过期先返回旧值并后台单飞刷新，冷启动首次也立即返回当前版本壳，面板打开不再同步等 GitHub 2–5 秒，前端等待期间显示「正在检查更新…」，实测 2.05s→2–3ms）；筛选选项缓存（`/Items/Filters` 等）在启动 8 秒后和手动扫描完成后后台预热，首次打开筛选面板不再同步等（实测 807ms→1ms）；探测队列中被实时删除的片源（`ErrNotFound`）降为 DEBUG，消除批量入库后删除造成的 WARN 刷屏；线上两台实例 SQLite 页缓存/mmap 调为 128MB / 512MB（lime `.env`、Art-Lime compose） |
| v1.23.36 | 运维面板「待处理 → 刮削失败」列表的季/单集名称补上所属剧名（如「地球脉动 3 Planet Earth III · 第 3 季」），不用再点进详情才知道是哪部剧；失败列表接口新增 `SeriesName` 字段，CSV 导出同步带剧名 |
| v1.23.35 | 单库单类型 `SortBy=DatePlayed` 倒序改用 `playstates` 冗余的 `library_id` / `item_type` 直接取当前用户播放记录，不再 join `items` 过滤（v1.23.34 复测冷请求仍 1.3s，热请求 20–30ms），未播放条目继续用 `items` 索引补尾 |
| v1.23.34 | 剧集列表剩余耗时优化：每页 200 部剧的 `ItemChildren`（季/集数）和 `WatchProgress`（播放进度）原查询靠 `items` 表逐集回表判断 type 并 LEFT JOIN playstates，热查询仍要 ~330ms（并发浏览多库时叠加放大）；迁移 0072 新增 `(series_id, type)` 部分覆盖索引 `idx_items_series_type`，季/集统计与总集数只扫索引，已看集数直接聚合 `playstates` 冗余的 `series_id`/`item_type` 列 |
| v1.23.33 | 修复 v1.23.32 上线复测发现的问题：`NextUp` 的 `watched` 虽已改用用户 playstates 索引，但仍按条目 id 回表 `items` 2600+ 次，冷缓存实测 3.6 秒；`playstates` 新增冗余列 `series_id` / `library_id` / `item_type`（迁移 0071 回填，`EnsurePlaystatesItemMeta` 触发器在新增播放记录或条目元数据变化时同步），`NextUp` 直接读这些列不再 join `items` |
| v1.23.32 | 列表与「接下来看」慢查询修复：线上 Pavue（Apple TV）并发首次浏览出现 142 条 2–38 秒慢请求，根因是 `NextUp` 的 watched 扫全库单集（24 万集）再查 playstates、`SortBy=DatePlayed` 对库内全部候选逐行相关子查询、随机排序读 1200 条整行、全局 Movie/Series 名称排序整行临时排序，把读池/CPU 占满拖慢所有列表。`NextUp` watched 改走用户自己的播放记录索引（实测 430ms→26ms）；DatePlayed 倒序先取用户播放记录再按名称补未播放条目（78ms→13ms，不再扫 9.5 万集）；库级随机排序改从覆盖索引取随机窗口 id 只回表 `limit` 条；迁移 0070 新增全局 Movie/Series 名称排序小索引，混排按类型各取前 `start+limit` 条合并；`DELETE /Videos/ActiveEncodings` 返回 204（之前 405） |
| v1.23.31 | 详情页与文件名解析继续优化：平台识别 40 条正则前加字面量预筛（`platformMatcher.hint`，不再对每个文件名逐条跑正则），平台名 token 匹配改预计算 map 查表，`strm.Parse` 整体再快约 3 倍（1000 集详情首次请求 179ms → 83ms，扫描/入库解析同步受益）；大列表轨道改为按列表顺序取前 100 个片源（不再遍历 map 随机挑选），超长剧前几集详情页能稳定拿到 MediaStreams |
| v1.23.30 | 超长剧集修复与详情页提速：`/Shows/{id}/Episodes` 未带 `Limit` 时按 Jellyfin 语义返回全部集（上限 `LIME_MAX_ITEMS`），不再默认截到 1000 集（蜡笔小新 2466 集、柯南 1274 集此前只显示前 1000 集）；文件名解析 `strm.Parse` 修复热路径里反复 `strings.NewReplacer` / `regexp.MustCompile`（`detectPlatform` 双层循环每个 token×平台都建 Replacer，536 集详情页首次请求 1.5s → 0.09s）；剧集列表同一请求内片源只查一次（`resolveDirectURLs` 与 `itemsToDto` 共用），父项 ID 去重，播放地址渲染单请求缓存设备 ID/STRM 模式/前缀，避免每集重复查库加锁 |
| v1.23.29 | 修复 v1.23.28 新索引被查询规划器误选导致库列表/最近添加排序变慢：`idx_items_lib_type_ep_order` 改为只覆盖 `Movie/Episode` 的部分索引（迁移 0069）；Movie/Episode 的 WHERE 用字面量类型条件让 SQLite 能证明命中部分索引；`DateLastContentAdded` 聚合子查询与原相关子查询显式 `INDEXED BY idx_items_lib_type_series_created`；新增查询计划与「混合 Episode+Series 不强用部分索引」回归测试 |
| v1.23.28 | 列表查询性能修复：无 `SortBy` 的库级 `Movie,Episode` 递归列表（默认按季/集/标题排序）新增覆盖索引 `idx_items_lib_type_ep_order`（迁移 0068）并改为先取一页 id 再回表，避免 9 万集大库整行回表 + 临时 B 树排序（实测单库 8–28 秒、连续遍历 9 个库 35 秒）；库列表 `SortBy=DateLastContentAdded` 的「剧集取最新一集入库时间」由逐行相关子查询改为按库一次聚合 `LEFT JOIN`（命中 `idx_items_lib_type_series_created` 覆盖索引），消除 SenPlayer 首页 8 库并发加载时的上千次随机索引查找（2–7 秒） |
| v1.23.27 | 探测优雅退出：`Prober` 增加根 context 与 `WaitGroup`，容器收到 SIGTERM 时先取消 8 个探测 worker 与后台调度循环（夜间探测、入库兜底 sweep、片源回填、精准队列、即时探测分批），立即终止在跑的 ffprobe/ffmpeg 并等待退出，再由 `main` 关闭数据库；停机中断的探测不再记为 `failed`（不会误入 24 小时失败冷却），消除每次重启日志里上百条 `probe load source failed ... sql: database is closed` 告警 |
| v1.23.26 | 片源探测新增「刚入库」规则：夜间探测范围增加「收藏 + 在追 + 最近 N 天入库」（新值 `watching_recent`，面板可选；最近入库按 `media_sources.ingested_at` 判断，只取待探测片源并走新增部分索引 `idx_media_sources_ingested_pending`）；探测进程新增入库兜底扫描：不依赖实时监控和夜间时间窗，定时把最近 7 天入库且仍未探测的片源放入低优先级队列，覆盖启动扫描 / 每日增量 / 手动刷新发现的条目（播放起播探测优先级不受影响）；面板待探测计数增加「收藏+在追+入库」一栏 |
| v1.23.25 | 继续观看横版封面修复：单集/季没有自己的图片时 DTO 继承剧集海报与背景图，并补 Jellyfin 标准字段 `ParentBackdropItemId` / `ParentBackdropImageTags`；单集图片端点缺图时回退到剧集图（修复未刮削单集在继续观看里显示空白或竖版海报）；`DateModified` / `DateLastSaved` 取 `updated_at` 与 `scraped_at` 较大值，刮削补图后客户端缓存能失效重取 |
| v1.23.24 | 修复 v1.23.23 迁移后 ANALYZE 统计更新导致启动回填 `BackfillRatingScores` 误选 `idx_items_rating_score` 普通索引、全扫 27 万条 `rating_score=0`（lime 冷盘启动回填 1m39s）；查询显式指定部分索引 `idx_items_rating_score_zero`，恢复毫秒级 |
| v1.23.23 | 扫描与入库性能、面板响应与通知稳定性：删除条目回迁（`ResolveTombstones`）查询补 `cloud_file_id <> ''` 命中已有部分索引并为 `sha1_etag` 新增部分索引，单次回迁从 4 秒降到毫秒级，每日增量扫描 2 分钟 → 数十秒、实时入库不再附带全表扫（`ItemIDByCloudFile` 同步修复）；运维面板统计 / 待处理汇总缓存过期改为先返回旧值并后台单飞刷新，空闲后首次打开不再同步卡 2–3 秒；入库通知失败按组指数退避（30 秒起、封顶 30 分钟）不再每 30 秒重试刷屏，并脱敏 Telegram 请求错误中泄漏的 Bot Token；相似推荐改走电影/剧集部分覆盖索引（新增 `sim_has_image` / `sim_has_overview` 列与同步触发器，迁移 0065–0066），冷查询不再随机回表读主表 |
| v1.23.22 | SQLite 读写连接池隔离：所有写操作（`Exec`/`Begin`）走独立单连接写池并在 Go 侧排队，读请求继续用 8 连接读池，实时入库/探测突发时写协程不再各占读池连接卡在 `BEGIN IMMEDIATE` 等待上，避免列表/图片/进度接口同时数秒延迟；`SimilarItems` 改为聚合 CTE 一次算完类型与演员匹配数并增加 60 秒结果缓存；用户库权限增加 15 秒缓存（授权/用户写操作立即失效）；图片缩放槽位自适应（CPU+2，4–8），原图不超过请求尺寸时只读图片头直接发原文件；整季刮削的单集元数据合并为单事务写入；`/favicon.ico` 返回品牌图标 |
| v1.23.21 | 性能与响应优化：相似推荐 `SimilarItems` 改为两阶段查询（先按打分取一页 id，再回表最终条目，避免把所有候选的 overview/people/genres 大字段搬进临时排序），并去掉 Similar 接口重复 `GetItem`；`UserByToken` 合并为单条子查询并增加 15 秒鉴权短缓存，用户/令牌写操作立即失效；`local:` 本地图片标签增加 10 秒进程内缓存，减少列表/详情请求反复 `os.Stat` 本地海报；APNG 动态封面改为先保存原图并立即返回 204，后台单 worker 串行转 GIF 再更新路径，转码失败保留 APNG，队列满时回退同步转码，LimeCine 批量上传不再出现 5–13 秒慢请求 |
| v1.23.20 | 片头片尾指纹提取不再影响播放：播放活跃期间（`activity.Active()`）延迟启动整季音频指纹，等播放结束 2 分钟后自动重试；正在跑的分析有看门狗，播放开始或面板关闭片头片尾时 1 秒内取消当前 ffmpeg 并退出（以前关闭后仍会继续跑完几十个远程 ffmpeg）；网络/共享门/上游并发等待都支持随取消退出；中止时清理 `segment_fingerprint_runs` 的 running 记录并把精准队列目标复位为 queued，避免这次没跑完的季被 7 天跳过 |
| v1.23.19 | 播放链路与后台任务优化：WebSocket 会话快照增加 1 秒短缓存并在进度/会话写入后立即失效，会话涉及的条目和剧集/季信息改为批量查询，多订阅者同时在线时不再每个心跳各查一轮库；实时监控增量入库改为先在事务外解析 STRM/NFO，再按 200 条/300ms（播放中 100ms）短事务批量写库，慢文件读取不再占着 SQLite 写锁拖慢进度心跳；PlaybackInfo 在首选片源已探测完成、无需等待时不再重复查一次片源列表；全量探测进度轮询只统计待探测片源总数，不再顺带执行收藏/在追聚合查询 |
| v1.23.18 | 库列表 `SortBy=DateLastContentAdded` 显式强制 `idx_items_lib_type_sort_cover` 覆盖索引，防止大库优化器误选 `idx_items_library_type_year_premiere` 逐行回表 |
| v1.23.17 | 修复启动回填末尾 `PRAGMA optimize` 在大库上执行完整 ANALYZE 持写锁约 50 秒导致的重启期进度写入 `SQLITE_BUSY`；改为同连接设置 `PRAGMA analysis_limit=400` 再 optimize |
| v1.23.16 | 启动与查询性能优化：启动维护/回填改为先只读判断再有实际改动才写库（孤儿清理 24 小时节流、`sort_key` 空值检查、刮削失败清理），避免重启后约 2 分钟写锁阻塞进度上报；SenPlayer/Emby 库列表 `SortBy=DateLastContentAdded` 先按覆盖索引取一页 ID 再回表取完整条目，避免冷缓存全库大字段排序；`/web/api/storage` 缓存过期后先返回旧值并后台刷新；新增 `/embywebsocket` 路由兼容 Kodi |
| v1.23.15 | Web 首页 / 媒体库页支持动态 GIF 封面：库封面 `.gif` 直接发原文件不再缩放转 JPEG（省掉每请求解码首帧再编码的 CPU），首页「放映室」与媒体库顶部大图去掉 `still=1`；Infuse 仍按 UA 返回首帧静态 JPEG，面板封面预览仍用 `still=1` 静态图 |
| v1.23.14 | Web 媒体库首次打开卡顿修复：首页「最近添加」多类型查询（类型 + 按入库时间倒序）改走 `(created_at, type)` 覆盖索引顺序扫描，不再临时排序整库并逐行回表（大库冷缓存 4 秒级）；首页剧集「最新」改为按入库时间倒序流式去重，不再 GROUP BY 整库单集；首页大图候选只取 id / 库 ID 轮转并跳过非电影/剧集索引项，最终只回表 20 条（迁移 0063） |
| v1.23.13 | 手机端交互优化：搜索页回填关键词并取消自动聚焦（避免返回时弹键盘）；筛选条改两列两行不再横向截断，无筛选时隐藏「清除筛选」；顶栏图标/搜索框、详情操作、返回和排序按钮触控高度提升到 40–42px（胶囊高 60px 仍上下居中）。后台与面板：保存任一设置面板后保留其他面板未保存的编辑；详情页预热在 critical 队列积压过半时退回普通队列，避免挤占起播探测；TheIntroDB 带 `duration_ms` 遇 5xx 自动去掉时长重试一次 |
| v1.23.12 | 手机端顶栏垂直居中：胶囊上下留白统一为 8px（原先下方为 0 贴着首屏大图），胶囊在顶部 72px 区域内上下居中；品牌、搜索框、图标按钮统一 38px 高、居中排布，修复品牌文字位置偏低；app.css 缓存版本 v37 |
| v1.23.11 | 修复手机端顶部导航发灰：顶栏在移动端为 `position: static`，`z-index` 不生效，首页常驻磨砂层 `.ambient-layer`（fixed z-index:0）叠在顶栏上方把文字/图标洗淡；改为 `position: relative`（重置 left/right）保留文档流并使 `z-index:40` 生效，亮暗主题导航恢复清晰 |
| v1.23.10 | 手机端导航可读性优化：顶栏改高不透明度深色玻璃并加对焦阴影，品牌/图标/搜索占位文字和搜索框边框整体提亮，亮暗主题与首页悬浮态同步加强；底部导航未选中项和分隔线对比度提升 |
| v1.23.9 | 修复 `nightly.Gate` 死锁：多个独占任务（如启动维护后的回填与封面预热）同时排队时，原来的 `writersWaiting==0` 判断会让双方互相等待；改为门空闲即可获取独占权，读者仍受写者优先约束，并补充回归测试 |
| v1.23.8 | 安全与后台任务优化：登录限速、日志和播放地址判断统一走可信代理边界（新增 `LIME_TRUSTED_PROXIES`），公网直连伪造转发头不能绕过限速/访问控制/无密码局域网限制；媒体与库图片写回/删除改为管理员权限并限制 APNG→GIF 并发；扫描结束的图片引用核对移到释放独占门之后；每日任务成功后才写 `daily_last_*`，失败自动重试最多 3 次（手动备份遇独占任务转后台排队返回 202）；搜索索引重建改为启动后台执行；探测失败片源 24 小时后自动重试；修复缩放图片 follower 绕过解码并发限制、原始直连 2xx 结果不缓存；CI 改为运行全部 `go test ./...` |
| v1.23.7 | 统一后台任务门控与每日调度：新增 `nightly` 独占/共享门，扫描、刮削、图片回填、失败重试、备份、封面、启动维护统一串行；探测低优先级/指纹分析走共享门不阻塞起播；入库刮削/探测合并去重队列，精准刷新不再触发整库刮削；每日任务统一调度并按日期持久化；回填/重试查询游标分页；实时对账跳过近期扫描并复用遍历规则；运维统计合并为单个心跳 |
| v1.23.6 | 片源探测优化：全量探测支持「立即全量」，不等夜间时间窗也不受夜间开关限制（仍受手动暂停与共享并发上限约束）；登记/取消/设置修改即时唤醒调度器，启动 2 分钟等待可被立即全量打断；立即全量只跑片源探测不压章节回填；夜间缺时长回填改走低优先级队列；任务卡片区分立即全量与夜间全量并显示等待/进度，按钮补充二次确认和准确提示 |
| v1.23.5 | 起播优化：PlaybackInfo 只等首选片源 ffprobe 且上限 3s→800ms，其余版本异步探测；serveStream 只为实际播放片源提优先级；上游并发始终预留起播槽位；实时入库批写 200 条/300ms 提交、播放中扫描批写 250ms 提交，避免大批入库时进度上报与起播卡 SQLite 写锁；通用剧集列表与 HomeScreen 继续观看/接下来观看预热直链；新增起播慢耗时日志 |
| v1.23.4 | 性能优化：运维统计全库轮询只在管理员面板活跃（最近 2 分钟有请求）时运行；图片接口改轻量字段查询并只校验一次 token；列表复用图片 tag 缓存、详情页轨道批量查询；超大列表（>300 条）轨道只给前 100 个片源；TheIntroDB 连续失败后全局退避且 `/MediaSegments` 同步等待 2.5s→800ms；图片引用核对按 `images` 目录 mtime 跳过未变化目录 |
| v1.23.3 | 修复图片缓存被删后无法恢复：扫库结束和「缺图回填」开始前会核对 `data/images` 引用文件，缺失的引用会被清空并重置检查状态，缺图回填 / 每日刮削可重新下载；文件都在时不写库、不影响正常库 |
| v1.23.2 | 修复列表直链预热放大：单次列表请求最多预热 20 个未命中片源（不再把上千集全部排队），详情页预热改为 urgent 队列 + Critical 优先级 + 1.5s 预算；起播解析忽略后台预热留下的负缓存；`MediaSourcesByItems` 批量查询分块（400） |
| v1.23.1 | 详情页预热起播：打开电影 / 单集详情时只预热当前条目的首选片源（高优先级探测 + 后台解析 PanSave → CDN 直链），PlaybackInfo / 302 直接命中；只处理当前这一个条目，不会触发整剧 / 整季任务（几千集的剧也只预热当前这一集）。PlaybackInfo 缓存命中提前到查库与 os.Stat 之前 |
| v1.23.0 | 性能优化：`/Shows/NextUp` 改为批量 SQL，不再逐部剧 N+1 查询（看过的剧多时首页更快）；进度心跳的播放会话与观看进度合并在同一事务提交，进度/已看变化后立即淘汰该用户该条目的 PlaybackInfo 30 秒缓存；整季音频指纹回填优先采样缺片头/片尾标记的集并在季内均匀铺开，长季后段缺口可补到 |
| v1.22.39 | 修复移动端导航置顶并重做正在播放卡片布局（保留 5 项信息，窄屏单列、大宽屏两列） |
| v1.22.38 | 移植 Abyss 玻璃视觉：悬浮玻璃顶栏/侧栏、药丸导航、卡片上浮、首页/详情/媒体库常驻磨砂背景 |
| v1.22.37 | 片头片尾精准队列「已加入的季」折叠显示，说明栏补 TheIntroDB 注册地址 |
| v1.22.36 | 接入 TheIntroDB 外部片头片尾库：预取 + 正负缓存 + 限速，零网盘流量填充片头片尾标记 |
| v1.22.35 | 运维面板统一按钮、输入框与标签页尺寸（32px 高、13px 字、6px 圆角） |
| v1.22.34 | 片头片尾精准提取：搜索结果/队列可见、覆盖判定修正（任一可播放集缺片头或片尾即待提取） |
| v1.22.33 | 播放器接口兼容与性能优化：外挂字幕流鉴权与 Range、流接口兼容 Emby、进度心跳会话复用与节流、Filters 支持 ParentId |
| v1.22.32 | 用户页设备与状态统计修正：只计有效设备、管理员会话接口不计活动、已失效设备折叠可移除 |
| v1.22.31 | 片头片尾分析与片源探测暂停解耦，章节回填排队/分析中进度纳入概览 |
| v1.22.30 | 概览「后台任务」常驻片头片尾分析，可直接开关并查看进度 |
| v1.22.29 | 播放进度上报兜底探测当前条目片源，播过即保存媒体信息 |
| v1.22.28 | 播放通知增加网盘来源行：开始/暂停/继续/停止通知在片名下显示网盘名（115 网盘 / 123 网盘 / 光鸭云盘等），优先按客户端上报的 `MediaSourceId` 取片源，缺失时回退默认片源 |
| v1.22.27 | 通知里的网盘名称统一映射，支持光鸭云盘；卡顿通知与入库通知不再显示原始网盘标识 |
| v1.22.26 | 媒体库管理顺序调整为 添加/编辑表单 → 媒体库列表 → 库封面；封面预览默认折叠，展开才按需加载，折叠状态在重渲染后保持 |
| v1.22.25 | 修复 Dockerfile 静态资源版本号注入未覆盖 `tokens.css`，避免新主题文件被长期缓存 |
| v1.22.24 | 运维面板与媒体库共用设计令牌（新增 `tokens.css`），统一暖黑 / 橄榄 / 纸感主题、圆角、阴影与标题字体 |
| v1.22.23 | 拖动排序改为整行按住拖动，去掉拖动柄和序号；区分点击与拖动，手机长按进入拖动，拖动时面板内部自动滚动 |
| v1.22.22 | 系统 → 播放重排为统一表单版式：宽屏两列、标签对齐、按面板分组保存（不再串写），保存后保留滚动位置，面板高度 3205→2637px |
| v1.22.21 | 用户列表「最后活动」记录播放/浏览请求，不再停在登录日；设备最近活动同步刷新 |
| v1.22.20 | 片源优先 / 片源名称改为 30px 紧凑标签流（6 项一行、11 项两行），拖动排序适配横向标签 |
| v1.22.19 | 媒体信息卡片改为横向滑动：桌面左右箭头、手机/触控板直接滑，到两端自动隐藏箭头 |
| v1.22.18 | 媒体详情页新增媒体信息卡片：展示视频 / 音频 / 字幕轨道的编码、分辨率、帧率、码率、HDR、位深、像素格式、语言、声道、采样率等，多片源可切换 |
| v1.22.17 | 识别开头方括号里的缩写发布组名；已知全名仍优先归一 |
| v1.22.16 | 片源优先 / 片源名称 / 用户播放偏好拖动排序松手自动保存，不再依赖保存按钮 |
| v1.22.15 | 组合发布组名优先取更长候选，避免截断成短片段 |
| v1.22.14 | 补全未识别发布组并过滤技术尾巴（分辨率、音轨、年份、字幕等），避免误判发布组 |
| v1.22.13 | 发布组优先取完整组名，组合组名不再只取最后一个 |
| v1.22.12 | 扩展平台与发布组识别（friDay / MyVideo / Viki / CATCHPLAY / iTunes / GooglePlay / PrimeVideo 等及大量压制组）；媒体库与播放设置拖动排序支持鼠标 / 触摸 / 触控笔 |
| v1.22.11 | 片源名称格式可配置：完整 / 标准 / 紧凑 / 极简预设，或自定义字段与顺序、分隔符、紧凑单位，保存即时生效 |
| v1.22.10 | 平台识别补充 friDay / MyVideo / Viki 等别名 |
| v1.22.9 | 版本列表显示平台和发布组，保留 SDR / HDR / DV、分辨率、帧率、大小、码率 |
| v1.22.8 | 媒体界面条目详情补「从库中移除」按钮，管理员可直接在详情页移除 |
| v1.22.7 | 运维面板支持单条从库中移除（仅删 LiMe 数据库，不动 STRM / 网盘；电影 / 单集 / 季 / 剧均可，扫描进行中返回 409） |
| v1.22.6 | 片源优先顺序自定义：全局默认 + 用户覆盖，按 HDR / DV / 分辨率重排，指定 `MediaSourceId` 仍优先；系统 → 播放与用户详情可配置 |
| v1.22.5 | 修复重启重复入库通知（对账跳过 trailers / extras 等目录，保留入库与通知状态）；补 `DateModified` / `DateLastSaved`、`AnyProviderIdEquals` 与 `SeriesId` 过滤 |
| v1.22.4 | 运维面板「正在播放」卡片重做：海报、剧名、集名、进度条，以及客户端 / 流媒体 / 视频 / 音频 / 用户；记录客户端版本与会话远端地址 |
| v1.22.3 | 补 Jellyfin 12.0 的 `/Items/{id}/Collections` 空列表接口，修复 Flow 等 SDK 反序列化失败 |
| v1.22.2 | 扫描写事务按时间上限提交（2 秒或 500 条先到先提交），避免慢库长时间占锁导致播放进度、通知等写入 `SQLITE_BUSY` |
| v1.22.1 | 探测失败可诊断：保留 HTTP 状态码、URL 去掉查询参数、按类别聚合失败；日志对播放凭证参数脱敏；SQLite 并发写增加 busy 重试 |
| v1.22.0 | 扫描失败按类别聚合（strm / nfo / img_missing / dir_unreadable / db_write），NFO 解析与编码错误、声明但缺失的图片可见，运维面板可展开失败原因；修复不足 1ms 耗时记录 |
| v1.21.6 | 扫描耗时不足 1ms 按 1ms 记录（修复 v1.21.5 的测试门禁问题） |
| v1.21.5 | 运维概览优化：待处理按缺 ID / 未刮 / 缺图 / 失败拆分且不重复计跨库；磁盘分数据盘 / 媒体盘 / 备份盘；扫描与刮削任务合并到后台任务区并定时刷新；卡片响应式布局 |
| v1.21.4 | 子目录读取失败时禁止扫描 / 对账删除条目，防止网盘或挂载抖动误删整片目录 |
| v1.21.3 | 进度上报请求体中的 UUID 形式 `ItemId` / `MediaSourceId` 还原为 32 位 ID，修复 Flow 播放无进度、无法续播 |
| v1.21.2 | 同路径 STRM 替换检测（`strm_ctime`，迁移 0058）；实时监控处理 NFO / 海报删除事件并清理失效的本地图片路径 |
| v1.21.1 | 通知 / Webhook 已配置密钥时回显星号，保存不覆盖真实 token；入库通知摘要显示 Bot Token 掩码 |
| v1.21.0 | 扫描进度按阶段计数（遍历 / 解析 / 写库 / 索引 / 清理 / 优化），面板支持不确定进度条与万/亿计数；本地剧集元数据与海报按剧集根目录缓存，避免每集重复解析 |
| v1.20.0 | 删除 STRM 后的空壳清理与播放记录迁移：`source_tombstones`（迁移 0057）保留播放记录、收藏与本地元数据一年，同云盘文件 / 番号 / TMDB / 季集重新入库时自动迁回；扫描 count=0 也清理空壳，空根目录仍保守跳过 |
| v1.19.1 | 实时 / 增量扫描自动补读后到的本地 NFO 与海报（`meta_sig`，迁移 0056）；剧集根目录 `tvshow.nfo` / 海报 / 背景图写入剧集；后到的本地数据继续覆盖 TMDB |
| v1.19.0 | 搜索演员 / 片名优先级可配（`search_match_order`、`search_person_match`、`search_person_actor_only`），搜索排序分档与 `COLLATE NOCASE`；`/Shows/NextUp` 补参数与去重、排除特辑季；HomeScreen 新增 NextUp 分区 |
| v1.18.4 | 媒体库管理点编辑自动滚动到表单并聚焦名称输入框，带高亮提示 |
| v1.18.3 | 修复搜索框按空格 / 删除键页面向上滚：顶栏改为 fixed，非首页补顶部内边距 |
| v1.18.2 | 卡片标题改单行省略、元信息收紧，放映室封面自适应多列 |
| v1.18.1 | 修复 WebUI 搜索时页面向上跳动：路由切换没有保存位置时明确回到顶部，搜索筛选变化回到结果顶部，运维面板 `#view` 增加滚动位置的保存/恢复；搜索框在部分 WebView 重绘后丢焦点时自动恢复，非输入状态下屏蔽 Backspace 后退。内存优化：海报按设备 DPR 输出 `srcset`（200/300/400），视口外海报用 `IntersectionObserver` 卸载、回到附近再恢复；列表首屏 60→40，卡片加 `content-visibility`。本机演示库实测搜索页图片解码内存 41.5MB→4.3MB（DPR 1），JS 堆无增长。 |
| v1.18.0 | Flow / Kotlin SDK 兼容补全：新增 `/HomeScreen/Meta`、`/HomeScreen/Sections`、`/HomeScreen/Section/{type}` 首页模块接口；中间件把客户端发来的 UUID 形式 ID 还原成 32 位十六进制（含路径与 userId/ParentId 等参数）；`MediaSourceInfo` / `MediaStreamInfo` 补齐 SDK 必填字段并修正枚举（`HDR10Plus`、字幕 `Embed`），避免 Flow 反序列化失败；`Overview` 恢复为默认字段。剧集统计：运维面板新增「剧集显示」全局开关（按季 / 全部集数），WebUI 详情显示「共 X 季 · Y 集 · Z 集未看」，全部集数按季分组、分页加载；剧集/季卡片显示总集数与未看数；Season 补 `RecursiveItemCount` 供客户端读取。WebUI 掉帧优化：顶栏和移动端底栏移除滚动区毛玻璃，Hero 雾层去掉无限动画，海报请求 600→400，运维面板列表卡片改纯色。 |
| v1.10.4 | 兼容 jellyfin-sdk-kotlin 1.9 客户端（Flow 等）的登录：`AuthenticateByName` 响应补全 SDK 必填字段——`SessionInfo` 增加 `LastPlaybackCheckIn`、`SupportsMediaControl`、`HasCustomDeviceName`；`User.Configuration` 由空对象改为完整 `UserConfiguration`（含 `PlayDefaultAudioTrack`、`SubtitleMode`、`GroupedFolders` 等 15 个字段）；`User.Policy` 补 `SyncPlayAccess`。修复客户端「Deserialization failed」。新增回归测试守住这些字段。 |
| v1.10.3 | 伪装 Jellyfin 版本提升到 12.0.0：Flow 等基于 SDK 1.9+ 的客户端把最低服务端版本定在 12.0.0，报 10.10.x 会直接拒绝连接。 |
| v1.10.2 | 特别篇：季号区分「显式」与默认值，`Season 0`/`Specials`/`SP`/`特别篇`/`特别节目` 目录不再被归到第 1 季，特篇季显示为「特别篇」；目录季号优先于文件名，`S00Exx` 也按显式季号处理。Web：播放进度条压到海报底部；没有 backdrop 时改用模糊暗化兜底，不再拿竖版海报硬铺；片源列表可悬停查看完整 URL。 |
| v1.10.1 | 搜索：新增单字 unigram 索引，单字（如「爱」「剧」）不再全表 LIKE；索引版本升到 3，升级后首次启动自动重建（29 万条约 1 分钟内，期间 HTTP 尚未监听）。实时监控：inotify Add 失败的目录进入重试队列，每分钟补回最多 2000 个；事件队列溢出（ErrEventOverflow）自动触发一次对账（5 分钟冷却）；媒体库根路径增删时整体重建 watch 并回收旧句柄；`/health/deep` 新增 `watch` 段（dirs/missed/limit/overflow_count/last_overflow_at），超过 80% 上限提前告警。 |
| v1.10.0 | 数据安全：媒体盘未挂载/库根不可用时禁止清理片源，避免误删整库与播放记录；实时对账改为先增后删。播放：PlaybackInfo 缓存前置且按用户/入口隔离、探测完成后回读时长，起播探测独立高优先级队列，直链解析失败不再拖累并发请求。Web：返回列表恢复滚动位置、内置播放器支持跳过片头/片尾和连续下一集、手机端主播放直接进内置播放器、加载更多防连点、任务面板局部刷新、日志搜索防抖、删除 API Key/禁用用户二次确认。刮削：先写元数据再补背景图/logo，TMDB 网络错误与 5xx 指数退避并读取 Retry-After，失败重试共用限速。探测：成功但无时长的片源 7 天后重探。搜索：相关性排序、首屏不满不再重复 COUNT、人物+媒体混搜总数修正。筛选：/Items/Filters2 返回真实音轨/字幕语言。启动：默认增量扫描、迁移按文件事务、补数据等首扫结束。 |
| v1.9.46 | 后台任务统一控制：扫描/刮削/备份/封面/图片回填/刮削重试/片头片尾分析都可在概览卡片直接开始；运行中可停止，探测支持暂停/继续；图片回填补齐停止能力 |
| v1.9.45 | 修复 v1.9.44 探测 worker 空转导致双实例持续占满一个 CPU 核；新增 115/PanSave 总并发硬上限（默认 6，范围 1-8），直链预热/后台任务默认改为 4（1-6），播放中给前台预留槽位，直链预热、播放解析、片源探测和片头片尾共用总并发 |
| v1.9.44 | 并发调度：直链预热/后台任务并发可配置，播放活动检测后自动给前台预留线程；探测拆高低优先级队列，夜间回填让路，空闲时后台可全速；直链预热批次合并，不再直接丢弃 |
| v1.9.43 | 片头片尾支持按媒体库规则：每个库可单独选择自动提取、片头/片尾自动/固定/关闭、四个自动偏移和固定时间；规则在返回时生效，旧片段不删除；手动标记优先；章节/指纹回填按库过滤 |
| v1.9.42 | 降低后台补时长日志噪音：已在探测中的片源不再重复计数，日志改为最多 5 分钟汇总一次；扫描结束后清空任务阶段，空闲任务不再显示上一轮的「阶段 清理」 |
| v1.9.41 | 诊断日志升级：日志落盘轮转、面板按功能筛选、临时 DEBUG、下载诊断包（日志+脱敏配置+任务状态）；扫描增加阶段/心跳/卡住告警和 goroutine 堆栈，HTTP 5xx/慢请求/面板写操作带 request_id；扫描/刮削/探测/监控补生命周期日志；任务面板实时刷新；修复清理剧集播放记录时误删收藏；面板统计请求按路由隔离，切页不再串 |
| v1.9.40 | Web UI 优化：运维面板切页防串页、请求超时与错误重试，媒体库页并行请求；首页媒体库最新只加载前 6 个、滚动加载其余；首屏主题初始化与启动占位；图片失败占位；弹窗 Esc/焦点、toast aria-live、媒体界面减少动态；加载更多改为追加 |
| v1.9.39 | Infuse 媒体库封面兼容：GIF 库封面对 Infuse 返回首帧静态 JPEG，SenPlayer / VidHub 继续返回动态 GIF；同一 URL 按 User-Agent 区分并加 Vary/private 缓存 |
| v1.9.38 | 安全与稳定性：Go 1.26 + x/image 0.48 修复 31 个可达漏洞；TMDB 错误日志脱敏 api_key；刮削连续失败 20 次自动熔断并标记失败；即时探测超过 50 条改为分批入队，不再整批跳过 |
| v1.9.37 | 移除媒体库文件夹后，全量扫描会清理该目录下的条目和播放记录；多版本/重复路径只删被移除目录的片源，不影响保留目录；保存路径变更自动触发扫描 |
| v1.9.36 | 媒体库支持一个库多个文件夹；面板自动列出容器内已挂载目录，下拉即可添加；允许任意已存在的挂载路径，目录选择器可退到根目录并手动输入 |
| v1.9.35 | 待处理页「一键重试」「一键补齐缺图」按钮常驻，0 条时置灰；重复条目提示区分跨库/同库，只提示不自动合并 |
| v1.9.34 | 演员列表按媒体库物化，修复 NGi 大库拉取超时；9.5 万演员单库 68 页从约 200 秒降到 2 秒级 |
| v1.9.33 | 提升大库探测吞吐，统一夜间探测语义 |
| v1.9.32 | 兼容旧类型 ID，自动清理孤儿刮削失败记录 |
| v1.9.31 | 兼容重复 query 参数形式的 Genres / GenreIds |
| v1.9.30 | 支持 GenreIds 筛选与类型关键词搜索 |
| v1.9.29 | 修复同一云盘文件被多份 STRM 引用时产生的无片源空壳 |
| v1.9.28 | 新增「一键重试失败条目」，锁定手动识别的 TMDB ID 不被重扫覆盖 |
| v1.9.27 | 新增缺图回填，自动补齐缺失的海报 / 背景图 |
| v1.9.26 | 后台任务支持停止、暂停和定时开关 |
| v1.9.25 | 新增后台任务进度面板；待识别列表忽略已有本地元数据的条目 |
| v1.9.24 | 无头像导演返回统一占位剪影 |
| v1.9.23 | 演员列表 / 详情返回头像 ImageTag |
| v1.9.22 | 扫描跳过 trailers / extras 等附加内容目录 |
| v1.9.21 | 扫描跟随软链接目录，兼容 DT_UNKNOWN 挂载 |
| v1.9.20 | 演员列表按 ParentId 过滤并补 DateCreated |
| v1.9.19 | 演员列表只保留演员署名，过滤导演与片商 |
| v1.9.18 | 演员 / 类型索引触发器去重，修复 UPSERT 报 UNIQUE |
| v1.9.17 | 提升 Webhook 投递可靠性、安全与入库时效 |
| v1.9.16 | 出站 Webhook 按 Emby 格式发送，通知页折叠简化 |
| v1.9.15 | `/Users/{id}/Views` 按 userId 收缩媒体库 |
| v1.9.14 | 支持本地视频库与演员头像写回 |
| v1.9.13 | 新增出站 Webhook 与入库回调，兼容 mdc_ng userId |
| v1.9.12 | 目录归并改看目录名，裸年份目录不再拆剧 |
| v1.9.11 | compose 合并为一份标准模板 |
| v1.9.10 | 自动建库同时探测 /strm 与 /media |
| v1.9.9 | 支持客户端「移除观看记录」：新增 `POST/DELETE /Users/{id}/Items/{itemId}/HideFromResume`，SenPlayer / VidHub / Hills / Filmly / Yamby 不再报「操作未确认」；只从继续观看隐藏，不清进度，重新播放自动恢复 |
| v1.9.8 | 播放记录可删除：面板每行「删除」、顶部「清空全部」（二次确认），只删记录不动观看进度；新增 `DELETE /web/api/playback-history/{id}` 与 `?all=1&confirm=1` |
| v1.9.7 | 系统页首次打开不再等版本检查（GitHub 请求改为渲染后异步补）；导航分组「其他」改名「管理」 |
| v1.9.6 | 演员搜索兜底改为默认开启（爆米花 / Filmly 搜演员名直接出作品）；面板「搜索」开关仍可关闭 |
| v1.9.5 | 详情接口固定返回 `People`（Hills 详情页不传 `Fields=People` 导致演员为空）；`Fields` 支持多个同名参数合并；请求日志记录 `Fields` |
| v1.9.4 | 修复退出登录后面板空白：登录成功时的退场动画类没清掉，卡片保持透明；`showLogin()` 现在会重置动效状态 |
| v1.9.3 | 登录页动效：两团缓慢漂移的青柠色背景光斑、卡片模糊升入、提交时外圈呼吸光、密码错误抖动、登录成功缩放虚化退场；全部尊重 `prefers-reduced-motion` |
| v1.9.2 | SenPlayer 搜索会把 Person 和媒体混在同一个 `IncludeItemTypes` 里，`/Users/{id}/Items` 现在把人物条目拼进同一结果（人物在前，分页合并）；修复演员搜索不起作用 |
| v1.9.1 | `/Search/Hints` 补 `includePeople` / `includeMedia` 的 camelCase 参数别名，Jellyfin 官方客户端（Android TV 等）能正常拿到人物提示 |
| v1.9.0 | 演员搜索：新增 `/People` 别名、`/Search/Hints`、`/Items?IncludeItemTypes=Person`；面板可选「搜演员名返回作品」兜底；登录按钮加加载态和提示；修复面板说明展开后第一段重复 |
| v1.8.0 | 背景图尺寸可选 w780 / w1280 / original，新刮削与「重新下载」都按该尺寸执行 |
| v1.7.3 | 用户表从 8 列压到 7 列：角色与状态合并、播放限制并成一行、操作改成文字链接，不再挤成两行 |
| v1.7.2 | 同一面板的多段说明合并成一个「展开」，短说明不再挂按钮，按钮改成主题色胶囊样式 |
| v1.7.1 | 窄屏导航收进 ☰ 按钮，平时只显示当前页；面板说明改为一句话 + [点击查看]，展开看全文 |
| v1.7.0 | 运维面板升级：顶栏异常红点、日志级别与关键词过滤、版本检查、概览常用操作、窄屏三列导航；长说明默认收成一行 |
| v1.6.3 | 修复启动扫描与实时监控对账并发抢 SQLite 写锁，导致首扫全部 database is locked、strm 计数为 0 |
| v1.6.2 | 同播反代地址校验只拦「同一主机 + 同一端口」，避免公网域名撞 443 时误报 |
| v1.6.1 | 多人同播面板改写文案：明确反代地址是 PanSave 的端口而非 LiMe 自己；保存时拦住「填成本机端口/留空」，新增反代可达性测试 |
| v1.6.0 | 概览重做（在播进度条与停止、待处理入口、磁盘/DB/内存健康行、媒体库折叠）；用户权限加预设模板、播放时段、登录流水、密码最短长度 |
| v1.5.2 | 修复静态样式缓存：`style.css` 版本号没 bump，浏览器用旧 CSS 导致折叠布局和 checkbox 修复不生效 |
| v1.5.2 | 修复静态样式缓存：`style.css` 版本号没 bump，浏览器用旧 CSS 导致折叠布局和 checkbox 修复不生效 |
| v1.5.1 | 访问控制面板改为折叠布局：整块收起只留一行摘要，省份与 IP 名单各自折叠，修复 checkbox 被撑开导致文字换行 |
| v1.5.0 | 用户管理升级：并发播放上限、播放/下载开关、设备列表与一键下线；新增访问控制（按国家/省份/IP 白名单或黑名单），地理库可在面板一键下载 |
| v1.4.8 | 内封字幕按简体 → 繁体 → 其他排序，默认选中简体，并截断到 20 条 |
| v1.4.7 | 待处理页计数与列表改为后台定时刷新，冷启动不再撞全表扫描 |
| v1.4.6 | 待处理页拆分为「计数 + 按标签加载」：首屏从 0.65s 降到 0.05s，列表按需拉取并缓存 60 秒 |
| v1.4.5 | 修复滚动箭头被 body 裁剪：留白加到 40px、箭头常驻半透明 |
| v1.4.3 | 修复按库最新入库不显示（/Items/Latest 返回数组），箭头对齐缩略图中心 |
| v1.4.2 | 首页精选改为评分主导：TMDB 评分 + 最多 0.5 分的近 30 天播放热度；修正播放次数统计只算 start 事件 |
| v1.4.0 | 媒体库首页改版：横向列表加左右滚动按钮（悬停显示、到边界禁用）、每个媒体库单独一行「最新入库」、统一 `--gutter` 留白、卡片悬停缩放与描边 |
| v1.3.6 | `PlaybackInfo` 返回标准字段 `StartPositionTicks`：已看完的集为 0，未看完为上次位置。修正 VidHub 切集时进度条停在上集时间的问题 |
| v1.3.5 | `PlaybackInfo` 加 30 秒响应缓存（按 设备 + 条目 + 片源 + UA），客户端起播前的连续探测不再重复查库 |
| v1.3.4 | 同一设备 10 分钟内重进同一视频复用 `PlaySessionId`，避免 PanSave 每换会话就复制一份新副本 |
| v1.3.3 | 待处理页默认每类 50 条（原 200），响应从 75KB 降到 25KB；实测并行查询在同一进程内反而更慢，保持串行 |
| v1.3.1 | 待处理页优化：启动后后台预热失败计数缓存、前端 60 秒内复用结果、支持 `?limit=` 显式调整条数 |
| v1.3.0 | 新增 `/health/deep`：查一次数据库（2 秒上限），返回 uptime、goroutine、内存和数据库延迟；容器 healthcheck 已切换 |
| v1.2.9 | 起播加速（跟跳 / DirectStreamUrl）与播放鉴权搬到面板，运行时 `atomic` 读取，保存即时生效 |
| v1.2.8 | 运维面板新增「多人同播」：模式、反代入口、反代域名；自动记录最近见过的 Host 供直接勾选 |
| v1.2.7 | 设备 ID 缺失时用 token 反查登录记录，保证 PanSave 能区分第二台设备 |
| v1.2.6 | 播放 URL 附带 `DeviceId` 参数：部分客户端请求 stream 时不带设备头 |
| v1.2.5 | 支持 PanSave 公网反代域名（`LIME_PROXY_HOSTS`），公网入口也能分配副本 |
| v1.2.4 | 内网直连 LiMe 端口时引导到反代入口，886 等入口同样能触发同播 |
| v1.2.3 | 同播模式下不再预解析 CDN 直链，避免客户端绕过反代 |
| v1.2.2 | 修正 `LIME_INTERNAL_URL` 覆盖反代地址的问题 |
| v1.2.1 | `LIME_MEDIA_PATH_STRM` 默认 auto：按请求来源自动判断，无需配置 |
| v1.2.0 | 支持 PanSave 115 复制同播：`MediaSources[].Path` 返回 STRM 原文供反代识别，播放地址仍走反代 |
| v1.1.3–v1.1.10 | 片源名补帧率与大小、播放日期与最后一集日期排序、CD 分盘按番号合并、清理空壳条目前先迁移播放记录，以及刮削、扫描的多项修复 |
| v1.1.2 | 补齐客户端下载 / 离线缓存契约：新增 `/Items/{id}/Download`、`/Items/{id}/File`，默认 302 到 CDN，不占服务端带宽；条目补 `CanDownload`，用户策略的 `EnableContentDownloading` 与下载端点统一开关；Web UI 片源行新增「下载」，Android App 内走原生下载桥。`LIME_DOWNLOAD_MODE=proxy` 可兜底不跟 302 的下载器，`off` 关闭下载 |
| v1.1.1 | 修正 SQLite 页缓存默认值：此前 config 一直传 64MB，覆盖了 store 层 32MB 的默认值，8 个连接上限 512MB；现在默认 32MB（合计上限 256MB），大库启动内存峰值明显下降。启动时的全库统计、图片统计、片头片尾待分析计数改为错峰执行，避免多个全表扫描同时填满页缓存 |
| v1.1.0 | 起播加速改为默认 `auto`：不写环境变量也会自动跟掉 PanSave 一跳并给 CDN 直链；500ms 超时、失败回退、连续失败 3 次熔断 5 分钟。`LIME_PLAYBACK_DIRECT_URL` 的 auto 只对 VidHub / SenPlayer / Yamby / Infuse 预解析；显式 `true`/`false` 保持原行为，老 compose 无需修改。系统 → 播放新增当前模式展示 |
| v1.0.60 | 修复「继续观看」：同一部剧多个单集都有进度时，只显示最近看的一集，不再整季铺满同一张海报；TotalRecordCount 和分页同步按合并结果计算 |
| v1.0.59 | 运维面板性能优化：全库统计、刮削失败汇总、图片目录统计加缓存与启动预热；系统页图片统计改为异步加载，不再阻塞首屏；带版本号的 JS/CSS 改为长缓存，入口 HTML 继续回源校验；概览与系统页打开明显更快 |
| v1.0.58 | 新增「待处理」页：没 TMDB ID / 刮削失败 / 缺图 / 重复条目集中展示，支持单条与批量重试；新增图片孤儿清理、扫描/刮削/备份任务历史、卡顿阈值面板可调、媒体库刮削状态筛选；系统页按常规/刮削与图片/播放/高级分组；修复暂停、切后台时误报播放卡顿 |
| v1.0.57 | 详情页新增「手动识别」：管理员可搜索 TMDB、选结果或直接填 ID，自动改绑并重新刮削；完善 README 与仓库介绍 |
| v1.0.56 | 海报尺寸可选 w342 / w500 / w780 / original；单集封面默认继承剧集大海报，可切回 TMDB 剧照；剧照尺寸可选 w92 / w185 / w300 / original，重下时只保留一个版本；新增单集封面清理 |
| v1.0.55 | 片头片尾支持按剧名精准提取；指纹并发与低码率片源可调 |
| v1.0.54 | Web UI 启用新 logo，重排登录页与侧栏品牌区 |
| v1.0.53 | 数据库备份目录可配置 |
| v1.0.52 | 播放前读取磁盘上的 `.strm` 校验地址；PanSave 批量重生成 pickcode 后自动修复数据库旧地址，长剧不再沿用旧链接 |
| v1.0.51 | PanSave 直链解析改用独立短连接（禁用 keep-alive），避免复用被上游静默关闭的空闲连接导致 8 秒超时；超时负缓存从 30 秒降到 5 秒，客户端取消不再缓存 |
| v1.0.50 | 播放起播只预热 2 集，避免一次性把整部未探测剧压给 PanSave 导致直链解析超时；单集看满 10 分钟后的整剧补探测限制为 50 集/次 |
| v1.0.49 | 片头片尾回填：整季缺失自动跑音频指纹、新集指纹采样失败自动整季重试、失败记录 7 天内不重复扫；默认只回填最近 14 天看到 ≥10 分钟的剧，老剧等观看到 10 分钟后再补；整季采样上限 16 集；运维面板新增「补齐缺失指纹」 |
| v1.0.43 | Infuse 8.x 兼容：补齐 `/UserViews`、`/UserViews/GroupingOptions`、`/Users/{id}/GroupingOptions`、`/UserItems/Resume`、`/Items/Latest`、`/UserItems/{id}/UserData`、`/UserFavoriteItems` 等接口；登录支持 query/form；Views 补 `DateCreated`；`DisplayPreferences` 字段类型修正；支持 camelCase 查询参数、`/Users/{id}/Items/` 尾斜杠、库 ID 当 item 查询；新增 `/Packages`；通知页待分析计数改后台缓存 |
| v1.0.42 | 新增 Telegram 入库通知：刮削完成后推送、同剧同季多集合并、电影逐部通知、16:9 海报降级、独立/共用 Bot、批量抑制与失败重试 |
| v1.0.41 | Web UI：继续观看中的单集统一用剧集海报；新增 `SeriesPrimaryImageTag`；手机端重做顶栏/底部导航、详情页、筛选、播放器与安全区适配 |
| v1.0.40 | 类型筛选/相似推荐改走 `item_genres`；筛选缓存过期后先返回旧值再后台刷新；新增磁盘/DB 延迟指标与 TG 健康告警；Random 排序改用随机窗口 |
| v1.0.39 | 快扫快照改用 64 位路径哈希 + 流式修剪，整库路径 map 内存约降到 1/3–1/4 |
| v1.0.38 | 启动时清理没有片源的电影/单集及变空的季、剧，修复历史遗留空壳条目 |
| v1.0.37 | 增量扫描的 changedIDs 每 2 万条分批展开演员，避免首次快扫时内存无限累积 |
| v1.0.36 | 演员筛选改走 `IN (SELECT item_id ...)`，让 SQLite 从 `item_persons` 索引驱动（55 条结果从 545ms 降到 1ms） |
| v1.0.35 | 演员筛选改 `item_persons` 关联表，不再全表解析 people JSON；扫描器单次扫描内每部剧/每季只写一次 |
| v1.0.34 | 大库优化：筛选面板 5 分钟缓存、补充索引、SQLite 参数调优、支持 `EnableTotalRecordCount=false`、启动补数据后台化、watch 目录数上报、卡顿记录保留 90 天 |
| v1.0.33 | Telegram 播放通知带 16:9 背景图（退回竖版海报）；新增播放卡顿监控、落库与告警 |
| v1.0.32 | 匹配段中心重新校准 lag，修正粗匹配半秒偏差导致的片尾起点偏早 |
| v1.0.31 | 边界回收阈值提到 0.7、最多回收 16 秒，修正片尾仍偏早 |
| v1.0.30 | 片头片尾边界用 4 秒窗收紧，避免片尾在正片结束前就跳 |
| v1.0.29 | 片头片尾 lag 搜索改 0.5 秒步长，修复半秒偏差导致整段识别不到 |
| v1.0.28 | 匹配窗从 3 秒放宽到 8 秒，避免片尾被截短后过不了长度门槛 |
| v1.0.27 | 季中换 OP/ED 支持单伙伴长匹配；只补缺失类型；解除 30 分钟去重误锁；章节名支持 OP2/ED2/NCOP/NCED；新增重分析接口 |
| v1.0.26 | 新集章节为空时自动补跑本季音频指纹 |
| v1.0.25 | 新入库条目立即探测并提取片头片尾，不等整轮扫描 |
| v1.0.24 | 年份排序以 TMDB 首播/上映日期为准 |
| v1.0.23 | 音频指纹识别片头片尾（无章节的剧可用），Emby 章节标记 |
| v1.0.22 | 手动标记片头片尾接口 `POST /web/api/segments` |
| v1.0.21 | 片段回填按观看状态排序，播放 10 / 20 分钟二次触发 |
| v1.0.20 | 片头片尾提取（章节）+ 预热与在看自动补齐 |
| v1.0.19 | 运行日志导出、运维面板限管理员、图标改内联 SVG |
| v1.0.18 | 已播判定改为 90%，进度心跳也参与；Stopped 位置为 0 时回退最后进度 |
| v1.0.16 | 会话 30 分钟不上屏、24 小时清理；会话并入概览；面板新增运行日志页 |
| v1.0.15 | 演员筛选：persons 索引、`PersonIds` 反查、本地 `tvshow.nfo` 演员挂到 Series |
| v1.0.6 | 新 logo 与青柠绿主题、公网直连不再需要 PanSave 中转 |
| v1.0.5 | 相似推荐打分、海报回填修复、同目录 STRM 归并、时长回填 |

**已完成**：服务骨架、认证、STRM 扫描、媒体库浏览、302 播放、续播、
TMDB 刮削、用户与 API Key、运维面板、实时监控、片头片尾、PanSave 115
复制同播、播放设置面板、深度健康检查。

**待做**：无章节剧的音频指纹覆盖率继续提升、原生 Web UI 播放器加跳过按钮。

## 已实现接口

```
GET  /health | /health/deep       ← 后者查库 + 运行时快照，数据库异常返回 503
GET  /System/Info/Public | /System/Info
GET  /System/Configuration | /System/Configuration/public
GET  /Branding/Configuration
GET  /Branding/Splashscreen | /Branding/logo.png   ← LiMe logo
POST /Users/AuthenticateByName
GET  /Users/Public | /Users | /Users/Me | /Users/{userId}
GET  /Users/{userId}/Views
GET  /Users/{userId}/Items/Latest | /Items/Resume
GET  /Items                       ← 主查询接口
GET  /Items/Counts | /Items/Filters
GET  /Genres | /Persons | /Studios
GET  /Items/{itemId}
GET  /Items/{itemId}/Similar
GET  /Shows/{seriesId}/Seasons | /Episodes
GET  /Shows/NextUp                  ← 「接下来看」
GET  /MediaSegments/{itemId}        ← 片头片尾
POST /Library/Refresh[?mode=fast]    ← 默认全量，fast 为增量
POST /Library/Media/Updated          ← PanSave 入库通知，按路径匹配库后增量扫描
POST /Items/{itemId}/Refresh          ← 只重解析该条目（剧集含其单集）
GET  /Library/VirtualFolders | /VirtualFolders/Query | /SelectableMediaFolders
GET  /Library/MediaFolders
GET  /QuickConnect/Enabled

# 播放
GET|POST /Items/{itemId}/PlaybackInfo
GET  /Videos/{itemId}/stream        ← 302 到 PanSave/网盘
GET  /Videos/{itemId}/{sourceId}/Subtitles/{index}/Stream.{format}
GET  /Videos/{itemId}/Subtitles/{index}/Stream.{format}
GET  /Audio/{itemId}/stream
POST /Sessions/Playing | /Progress | /Stopped
GET  /Sessions

# 续播 / 观看状态
GET  /Users/{userId}/Items/Resume   ← 真实续播列表
GET  /UserItems/Resume              ← Infuse 8.x 新接口
GET  /Items/Latest                  ← Infuse 8.x 新接口
GET  /UserViews                     ← Infuse 8.x 新接口
GET  /UserItems/{itemId}/UserData
POST|DELETE /Users/{userId}/PlayedItems/{itemId}
POST|DELETE /Users/{userId}/FavoriteItems/{itemId}
POST|DELETE /UserPlayedItems/{itemId}
POST|DELETE /UserFavoriteItems/{itemId}

# 用户与凭据
POST   /Users/New                        ← 新建用户（管理员）
POST   /Users/{userId}                   ← 改名（本人或管理员）
DELETE /Users/{userId}                   ← 删除用户（管理员）
POST   /Users/{userId}/Password          ← 改密码 / 管理员重置
POST   /Users/{userId}/Policy            ← 管理员/禁用状态
POST   /Sessions/Logout                  ← 吊销当前 token
GET|POST /Auth/Keys                      ← 列出 / 生成 API Key（管理员）
DELETE /Auth/Keys/{key}                  ← 删除 API Key（管理员）

# 刮削
GET  /Items/{itemId}/Images/{imageType}   ← 海报/背景图（本地文件）
GET|POST /web/api/scrape                  查询 / 触发刮削

# 运维面板
GET  /                 → 媒体界面
GET  /web/             运维面板（管理员）
GET  /web/api/stats    统计 + 扫描/刮削状态 + 磁盘/DB 延迟/WatchDirs
GET  /web/api/logs     运行日志（环形缓存 1000 条）
GET  /web/api/logs/export  下载诊断包 .zip
POST /web/api/logs/debug   临时开启 DEBUG（默认 30 分钟）
DELETE /web/api/logs/debug 关闭临时 DEBUG
GET|POST /web/api/scan 查询 / 触发扫描
GET|POST /web/api/libraries             列出 / 新建媒体库
PUT|DELETE /web/api/libraries/{id}      修改 / 删除媒体库
POST /web/api/libraries/{id}/scan       只扫描指定库
GET  /web/api/browse?path=/strm         列出可选的子目录
GET|PUT  /web/api/settings              读写面板设置（含 Telegram、实时监控、片头片尾）
GET  /web/api/users                     用户列表（含并发上限、播放/下载开关、设备数）
GET  /web/api/users/{id}/devices        设备列表
DELETE /web/api/users/{id}/devices/{deviceId}  踢下线并吊销该设备凭据
GET|PUT  /web/api/access-control        读写访问控制规则（PUT 加 DryRun 只预演不保存）
POST /web/api/access-control/geoip      下载/更新 ip2region 地理库
DELETE /web/api/sessions/{id}           结束一条正在播放的会话
GET  /web/api/login-log                 登录流水（?userId=&limit=）
GET|POST /web/api/scrape                查询 / 触发刮削
GET  /web/api/scrape/failures           刮削失败列表（?format=csv 导出）
GET|POST /web/api/images/posters        海报回填
GET|POST /web/api/images/backdrops      背景图回填
GET  /web/api/playback-history          播放历史（保留 7 天）
GET  /web/api/stalls                    播放卡顿记录（?days=&limit=）
GET  /web/api/segments/libraries         读取按媒体库片头片尾规则
PUT  /web/api/segments/libraries/{id}    保存单个媒体库规则
DELETE /web/api/segments/libraries/{id}  恢复默认规则
POST /web/api/segments/scan             批量补齐片头片尾
POST /web/api/segments/fingerprint/backfill  补齐整季缺失的音频指纹
POST /web/api/segments                  手动写入片头片尾
POST /web/api/segments/reset            清除片段与分析状态，重新分析
POST /web/api/segments/fingerprint      跑指定季的音频指纹
GET  /web/api/play-target               获取播放器协议链接
GET  /web/api/playlist.m3u              导出 m3u
POST /web/api/notify/test               发送播放通知测试消息
POST /web/api/notify/ingest-test        发送入库通知测试消息
POST /web/api/backup                    立即备份数据库
```

`/Items`、`/Items/{id}`、`/Items/Resume` 返回的 `UserData` 带真实数据：
`PlaybackPositionTicks`、`Played`、`PlayCount`、`IsFavorite`、`PlayedPercentage`，
剧集/季额外带 `UnplayedItemCount`（未看集数角标）。

## 自测脚本

- `tools/verify_m5.py`：登录 → 上报进度 → 续播列表 → 标记已看 → 收藏
- `tools/verify_m4.py`：刮削状态 → 元数据/海报 → 图片端点 → 重扫不丢数据

```bash
LIME_BASE=http://127.0.0.1:886 LIME_USER=Lime ADMIN_PASS=你的密码 python tools/verify_m5.py
LIME_BASE=http://127.0.0.1:886 LIME_USER=Lime ADMIN_PASS=你的密码 python tools/verify_m4.py
```

> `LIME_BASE` 默认 `http://127.0.0.1:886`，`LIME_USER` 默认 `Lime`（首次启动的默认管理员）。
> 脚本会临时改动进度 / 收藏 / 已看并在结束时清理，建议指向测试或低峰实例。

## 本地开发

需要 Go 1.26+。片源探测（ffprobe）与音频指纹（ffmpeg）依赖系统 PATH 里的 `ffprobe` / `ffmpeg`，
未安装时相应能力自动降级并打告警，不影响扫描、刮削和 302 播放。

```bash
go build -o lime ./cmd/lime
LIME_DATA_DIR=./data LIME_HTTP_ADDR=:886 ./lime
```

测试登录：

```bash
curl -s -X POST http://127.0.0.1:886/Users/AuthenticateByName \
  -H 'Content-Type: application/json' \
  -H 'Authorization: MediaBrowser Client="Test", Device="PC", DeviceId="dev1", Version="1.0"' \
  -d '{"Username":"Lime","Pw":"change-me"}'
```

## 目录结构

```
cmd/lime/                 入口、启动扫描、每日调度、优雅退出
internal/
  api/                    HTTP 路由（router.go）、中间件、Jellyfin/Emby 兼容 handler
    assets/               go:embed 的品牌图与封面字体
  config/                 环境变量配置
  dto/                    Jellyfin 兼容 JSON 结构
  library/                STRM 扫描器、实时监控（fsnotify）、条目归并
  strm/                   STRM 解析 + 文件名/目录名解析
  nfo/                    本地 .nfo / poster.jpg 解析
  probe/                  ffprobe 探测（轨道、时长、章节、音频指纹）
  scrape/                 TMDB 刮削、海报/背景图/logo 回填
  tmdb/                   TMDB API 客户端 + 图片下载
  notify/                 Telegram 播放通知 + Webhook
  pinyin/                 拼音与首字母排序
  dovi/                   杜比视界线索解析（文件名/版本名）
  geo/                    ip2region 地域访问控制
  streamrank/             片源质量排序
  upstream/               115/PanSave 上游并发限制
  logbuf/                 日志缓冲、级别与文件轮转
  nightly/                重 IO 任务全局独占门（FIFO）
  activity/               当前播放活跃度（并发预留用）
  version/                产品版本注入（ldflags）
  webui/                  内嵌媒体界面（app/）、运维面板（ops/）与入口页
  store/                  SQLite 访问 + 迁移
    migrations/           SQL 迁移，按文件名顺序执行
tools/
  embyimport/             Emby 用户/播放记录导入 CLI
  bench/                  只读接口压测脚本
  ops-smoke/              运维面板无头浏览器冒烟（Node 22+）
  verify_m4.py / verify_m5.py   接口自测脚本
  dockerhub-sync.sh / dockerhub_sync.py   Docker Hub 介绍页同步
```

## 社区与许可证

- **频道** <https://t.me/Lime_see>：版本发布、本次更新内容、已知问题
- **群组** <https://t.me/Lime_seee>：使用讨论、问题反馈
- **Docker Hub** <https://hub.docker.com/r/lixxh/lime>

打 `v*` tag 后，CI 会把版本号和更新列表自动推送到频道。

MIT。本项目按 Jellyfin 的公开 API 契约独立实现，与 Jellyfin 项目无隶属关系。

内置的封面字体 `NotoSansSC-Black-gb.ttf` 来自 Noto Sans SC，按 SIL Open Font
License 1.1 分发，许可证见 `internal/api/assets/fonts/OFL.txt`。
