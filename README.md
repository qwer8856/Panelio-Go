# Panelio Go

Go / PostgreSQL / Redis 媒体服务与管理后台。目标仓库：
[qwer8856/Panelio-Go](https://github.com/qwer8856/Panelio-Go)。

**当前源码为开发版本，数据库 schema 为 20。** 已发布的打包版本为 `gongjuren8856/panelio-go:1.0.4`（schema 19，发布时同步更新 `latest`），
首次安装推荐使用下方的 1Panel 镜像编排，无需在服务器编译源码。
已支持本地多媒体库、全量/增量扫描、TMDB / TVDB / 本地 NFO
匹配与豆瓣兼容接口、STRM、Google Drive 浏览与分块下载、MP 整理文件经内置服务上传到 Drive、Telegram Bot/Webhook 和持久通知。
Google / qB / Telegram 的测试使用本地模拟服务；真实账号、公网 Webhook 和第三方播放器尚未联调。
另提供数据库配置中心、访问管控、日志搜索/留存、字幕上传与关联、重复/缺集检查、
Google 分享单文件本地下载和挂载目录检查。Drive 变更游标、云端复制、Workspace 文件导出、
外部字幕搜索、求片/旧业务迁移、302 和完整 Emby 协议仍未完成。

用户管理支持新增/编辑、条件筛选、列设置、详情、批量启停、到期、独立并发及线路授权。
节点页支持手动接入地址增改、检测和反代配置；入口令牌验证后记录线路流量与登录。
外部节点部署、真正的播放出口路由、独立限速/流量配额仍待接入。

当前源码包含按已登录参考站核对后的后台基础布局调整，支持 `#/dashboard`、`#/libraries`、
`#/storage/sources`、`#/tasks/scrape`、`#/system/logs` 等管理页面路径；原短路径书签继续兼容。
这只涉及页面导航与现有功能的布局，不表示兼容参考站的私有 API。后端继续使用 Panelio 自身 `/api/v1/`。
该批调整尚未进入上述 `1.0.4` 数字镜像；虚拟库、WebDAV/FUSE、在线/AI字幕、求片、302和网页门户仍未完成。

媒体管理已改为“左侧媒体库导航、右侧库内容/来源目录”的布局，新增媒体库入口位于页面顶部。
新建与编辑弹窗支持启用、内容类型、16:9 封面预览；可填写 HTTPS 图片地址或上传不超过 2 MiB 的 PNG/JPEG。
新建媒体库可在同一表单选择多个本地/已授权 Google 来源目录，媒体库和来源在一个数据库事务中保存；
不同物理作品文件夹仍分别展示。编辑已有来源从“来源目录”页签进入，虚拟库入口在功能接入前保持禁用。
schema 19→20 通过增量迁移添加封面字段，不要求重建数据库。

元数据与新生成的 STRM 按“媒体库 → 来源 → 原文件夹”归类，支持目录浏览；
默认刮削并发可在“系统配置 → 媒体与刮削”保存，新建刮削或同步刮削 STRM 任务时也可单独指定 1–20。
系统配置保留站点、媒体与刮削、Telegram；节点与分流、云盘管理和访问管控从侧栏进入。
弹窗支持点击外部空白关闭，提交期间防止误关。
“云盘管理 → 添加云盘”先选择存储类型，Google Drive 与本地磁盘提供彩色图标。
传输服务提供独立的 MP 整理目录上传设置；Google Drive 使用一个 OAuth 连接访问个人盘和有权限的共享云端硬盘。
配置保存和连接测试的结果会显示在配置弹窗内；保存失败保留输入，新建连接默认启用。
云盘页按授权账号展示挂载卡片，一个 Google 连接只显示一张卡片；个人空间和共享空间在文件浏览器内切换。
顶部使用搜索、状态与类型筛选、卡片/列表切换，保留本地挂载和添加云盘入口。
“浏览文件”进入独立的文件管理页，自动读取当前云盘目录；提供云盘导航、文件夹打开、
上级/面包屑返回、当前目录搜索、分页及列表/网格切换。文件详情可创建下载到传输目录的任务。

## Docker Compose

需要 Linux amd64、Docker Engine 和 Compose V2。将完整仓库克隆到 `/opt/panel-go`；
这个目录同时作为部署根目录，包含编排、环境配置、源码和每个有状态服务的数据目录：

```bash
git clone https://github.com/qwer8856/Panelio-Go.git /opt/panel-go
cd /opt/panel-go
cp .env.example .env
chmod 600 .env
mkdir -p panelio/media panelio/downloads panelio/transfer panelio/organized panelio/cache postgres/data redis/data
chown 65532:65532 panelio/transfer panelio/cache
```

目录用途如下：

```text
/opt/panel-go/
├── .env
├── docker-compose.yml
├── Dockerfile          # Go 源码也直接位于此目录
├── panelio/
│   ├── media/          # 媒体文件，只读挂载
│   ├── downloads/      # 可选 qB 完成目录，只读挂载
│   ├── transfer/       # Drive 下载和续传文件
│   └── organized/      # MoviePilot 整理输出，只读挂载
├── postgres/data/      # PostgreSQL 持久数据库
└── redis/data/         # Redis 独立目录；当前配置仍使用短期内存状态
```

编辑 `/opt/panel-go/.env`，为 PostgreSQL 和 Redis 设置不同的随机密码，
并将数据库/Redis 连接串中的密码同步替换；密码特殊字符须 URL 编码。
媒体目录容器内路径固定为 `/media`；qB 完成目录容器内路径为 `/downloads`，
不使用 qB 时可以留空。`/transfer` 独立可写，文件不会自动加入媒体库。
Docker 会将 PostgreSQL 首次初始化到 `/opt/panel-go/postgres/data`。

当前从源码部署时，需要克隆完整仓库，在仓库目录中准备上述 `.env`、媒体路径与稳定的传输密钥，再运行：

```bash
# 在 /opt/panel-go 根目录执行；先按前文填写 .env 和准备目录。
docker compose -f docker-compose.build.yml build panelio
docker compose -f docker-compose.build.yml up -d
```

`docker-compose.build.yml` 是单文件源码编排，两个应用服务统一使用本地构建的 `panelio-go:source` 镜像。
此模式下，后文的 `docker compose` 管理命令也要带上 `-f docker-compose.build.yml`。
原来的 `docker-compose.yml` 配合 `docker-compose.source.yml` 覆盖配置仍可使用。
源码在 `/opt/panel-go/` 仓库根目录，编排使用 `build.context: .`。不要把源码放进
`/opt/panel-go/media-server/` 子目录后直接运行此 Compose，否则 Docker 构建上下文会指向错误位置。

使用已发布镜像启动：

```bash
docker compose pull
docker compose up -d
docker compose ps -a
docker compose logs --tail=100 migrate panelio
```

PostgreSQL 就绪后，`migrate` 自动执行数据库升级，成功退出后才启动应用；退出码 0 是正常状态。
Redis 保存共享限频等短期状态，持久业务记录在 PostgreSQL 卷中。PG、Redis 不开放宿主机端口。
应用通过内置 `healthcheck` 检查数据库版本与依赖就绪状态。

第一次启动后，在 Bash 终端建立管理员。密码隐藏输入，经标准输入传给程序，不放入命令参数：

```bash
read -r -s -p '管理员密码（12–72 个 UTF-8 字节）: ' panelio_admin_password
printf '\n'
printf '%s\n' "$panelio_admin_password" | docker compose run --rm --no-deps -T panelio admin-add admin
unset panelio_admin_password
```

普通原生播放账号使用同样方式将 `admin-add admin` 替换为 `user-add 用户名`。
源码部署时加上 `-f docker-compose.build.yml`；1Panel 部署时在其编排目录执行，
若文件名不是默认的 `compose.yml` / `docker-compose.yml`，加上 `-f 实际编排文件名`。
账号按 `PANELIO_MEDIA_SERVER_ID` 隔离，该 ID 初始化后保持固定。

管理入口为 `https://你的管理域名/admin/`。网页默认发布到宿主机 `127.0.0.1:8097`，播放为`127.0.0.1:6097`，
宿主机端口可在`.env`分别设置`PANELIO_MEDIA_WEB_HOST_PORT`和`PANELIO_MEDIA_PLAYBACK_HOST_PORT`；
容器内网页和播放服务默认仍监听8097和6097。修改宿主机端口后重新创建Compose服务。
通过 HTTPS 反代访问，反代保留正确的 Host；Cookie 默认 Secure。仅本机 HTTP 验证时才设置
`PANELIO_MEDIA_COOKIE_SECURE=false`。需要真实来源 IP 时，填入实际受控反代的 CIDR，
不要将整个互联网设置为可信代理。

## 1Panel 编排

在 1Panel “容器 → 编排”中将编排文件设为仓库中的 `docker-compose.1panel.yml`。
`.env` 必须实际存在于 `/opt/panel-go/.env`；
1Panel 自己保存编排文件的目录可以是 `/opt/1panel/docker/compose/paneliogo`，
因为该编排使用绝对路径加载配置和数据。不要把编排 YAML 保存为 `.env`，两者是不同文件。
端口默认映射为`127.0.0.1:8097:8097`与`127.0.0.1:6097:6097`，供宿主机反代使用。
如需改宿主机端口，设置`.env`中的`PANELIO_MEDIA_WEB_HOST_PORT`和`PANELIO_MEDIA_PLAYBACK_HOST_PORT`；
若当前1Panel未将`/opt/panel-go/.env`用于Compose变量插值，可在编排变量中设置，或直接编辑`ports`值。
该文件直接拉取 `gongjuren8856/panelio-go:1.0.4`，迁移服务和面板共用镜像。
PostgreSQL 与 Redis 使用官方镜像；`migrate` 成功退出后有 3 个长期运行容器。

先通过 SSH 准备配置模板和目录；已有 `.env` 时保留原文件和加密密钥：

```bash
mkdir -p /opt/panel-go
cd /opt/panel-go
if [ ! -f .env ]; then
  curl --fail --location https://raw.githubusercontent.com/qwer8856/Panelio-Go/main/.env.example --output .env
fi
chmod 600 /opt/panel-go/.env
mkdir -p /opt/panel-go/panelio/media /opt/panel-go/panelio/downloads /opt/panel-go/panelio/organized
mkdir -p /opt/panel-go/panelio/transfer /opt/panel-go/panelio/cache /opt/panel-go/postgres/data /opt/panel-go/redis/data
chown 65532:65532 /opt/panel-go/panelio/transfer /opt/panel-go/panelio/cache
chown 70:70 /opt/panel-go/postgres/data
chown 999:1000 /opt/panel-go/redis/data
```

编辑 `/opt/panel-go/.env` 中的 PG/Redis 密码，并同步改好连接串后，再让 1Panel 校验编排。
还需设置稳定的 `PANELIO_MEDIA_TRANSFER_KEY`，用于加密面板保存的第三方凭据与 STRM。
源码可以继续保留在 `/opt/panel-go/source` 供自行构建，但镜像版不依赖这个目录。

1. 在 1Panel 的“容器 → 编排”中使用 `docker-compose.1panel.yml` 的文本，
   `.env` 放在 `/opt/panel-go/.env`。1Panel 的编排存放目录可以保持默认。
2. 确认 `.env` 与媒体路径后拉取并启动。检查 PostgreSQL / Redis 健康、migrate 成功退出、
   panelio 健康；在该编排目录的终端执行上面的管理员初始化命令。
3. 创建网站反向代理并开启 HTTPS。宿主机运行的反代可使用 `http://127.0.0.1:8097`。
   若 1Panel OpenResty 在容器中，将它接入 `panelio-go-web` 网络，再使用
   `http://panelio-go:8097`。可在容器网络设置中接入，或执行以下命令（替换真实容器名）：

   ```bash
   docker network connect panelio-go-web 实际OpenResty容器名
   ```

   OpenResty 容器重新创建后需核对网络连接。容器内的 `127.0.0.1` 指向自身，不能用它代替应用容器。
4. 访问 `/admin/` 登录。修改 `.env` 后重新创建对应容器；仅点击重启不会重新注入环境变量。

## 更新、备份与代理

“节点与分流”按节点概况、节点管理与播放设置组织。本机“内置媒体服务”随 Panelio 容器运行，
负责文件读取、扫库刮削和 Emby 登录/媒体列表/播放接口；不会额外创建一个容器。用户通过可达的
节点线路或手动反代入口连接此服务。节点名称可以编辑，内置线路标识由部署环境决定。
网页管理默认监听8097；Emby登录、媒体浏览、播放、图片和STRM播放监听6097。
“播放设置 → 播放端口”可保存1024–65535的端口，重启应用后生效；留空使用
`PANELIO_MEDIA_PLAYBACK_LISTEN`（默认`0.0.0.0:6097`），保存值优先于环境变量。
网页端口与播放端口不能相同。端口被占用时应用启动报出明确错误，不会只启动网页服务。
修改后必须同步Compose的`ports`和反代上游，例如改为6197时映射`127.0.0.1:6197:6197`。
播放公开HTTPS地址也在此处设置，供STRM和默认用户线路使用；留空沿用系统公开地址，
该地址也必须能转发播放接口。Telegram回调继续使用系统公开地址和网页端口。
节点管理支持角色筛选、搜索、卡片/表格视图、详情、手动地址编辑、健康检测和反代配置。
新增反代地址时，名称自定、用途选择“接入入口”，域名填写 `media.example.com`，协议 HTTPS，
端口和路径通常留空。先将域名指向实际反代服务器，并在 1Panel 创建 HTTPS 反代站点。
保存入口后点击“反代配置”，把生成的 `X-Panelio-Entry-Token` 等配置放到该站点转发的 location 中。
该令牌由面板生成，只保存在反代配置中；用户使用普通账号登录，不需要填写此令牌。
播放域名同机 OpenResty 使用 host 网络时，上游为 `http://127.0.0.1:6097/`；使用容器桥接网络时，
先将 OpenResty 加入 `panelio-go-web`，上游使用 `http://panelio-go:6097/`。管理域名继续转发8097。
远端反代须使用它可达的面板上游地址，不能填写远端机器自己的 `127.0.0.1`。
保存并重载反代后检测入口 `/health` 和 `/emby/System/Info/Public`（后者应返回JSON和HTTP200）。
Emby客户端填写播放入口的HTTPS根地址，通常使用443；不要填写`/admin/`。
管理员和普通用户均可用已有账号登录Emby兼容接口；错误密码为401，404应检查域名、路径、上游和镜像版本。
Emby路径大小写兼容，支持`/System/Info/Public`与`/emby/system/info/public`；管理接口不会暴露在播放端口。
仅保存地址记录不会创建网站、证书、DNS 或反代服务；“播放出口”目前尚未接入。
播放设置采用左侧功能分类、右侧配置与状态，手机端分“功能/配置”两步；CDN 连通性检测和访问并发
规则沿用实际接口，规则可在本页保存。VFS 文件缓存、图片缓存和播放时后台 FFprobe 探测已接入；
远程节点部署和 302 拓扑尚未接入。Google 检测指标是 TLS 连接时延，不表示下载吞吐速度。

每次新打包递增版本，顺序为 `1.0.1 → … → 1.0.10 → 1.1.1 → … → 1.10.10 → 2.0.1`，之后依此类推。
`VERSION` 记录当前打包版本，数字版本只对应一次打包，后续新包不覆盖旧标签；上传失败时可以重试推送同一包。
构建镜像时使用 `--build-arg APP_VERSION=<VERSION 中的版本>`，并同步更新部署编排及 `latest`。

Compose 默认固定 `gongjuren8856/panelio-go:1.0.4`。使用滚动版本时，将文件中两处应用镜像
一起改为 `gongjuren8856/panelio-go:latest`。正式更新前备份 PostgreSQL、`.env` 和媒体文件：

```bash
docker compose exec -T postgres sh -c 'pg_dump -U "$POSTGRES_USER" -d "$POSTGRES_DB" -Fc' > panelio-backup.dump
docker compose pull
docker compose stop panelio
docker compose run --rm migrate
docker compose up -d --force-recreate panelio
```

升级不需要清空数据库或删除数据卷。回退涉及结构升级时，须同时恢复对应版本的数据库与配置备份。
当前控制台日志版本使用 schema 19。迁移成功后再启动新面板；1Panel 更新时需同时使用新镜像执行
`migrate`，仅替换面板容器不会升级数据库。迁移沿用原有数据，不需要删除 PostgreSQL 目录。

HTTP/HTTPS 与 SOCKS5 代理示例位于 `.env.example`，通过 Compose 的 `env_file` 注入。
宿主机代理使用 `host.docker.internal`；其他机器使用容器可达地址。Google IP 优选默认关闭，
开启后只优化下载连接，不增加账号/API 额度；配置代理时继续使用代理路径。

## Google Drive、qBittorrent 与 Telegram

### Google Drive

首次部署先设置稳定的 32 字节 `PANELIO_MEDIA_TRANSFER_KEY` 和 `/transfer` 可写目录：

```bash
openssl rand -base64 32 | tr '+/' '-_' | tr -d '=\n'
```

将命令输出填入 `.env`。密钥通过 AES-GCM 加密 Drive resumable session URL 和“存储接入”页面保存的
Google Drive / qBittorrent 凭据。密钥不会存进数据库；备份 `.env` 时必须保留，轮换后旧凭据和上传会话无法解密。
更改部署环境后需要重新创建面板容器；仅重启不会读取新的 `.env`。
若弹窗提示“未配置 PANELIO_MEDIA_TRANSFER_KEY”，先完成该启动配置，再保存 OAuth 凭据。

登录后台“存储接入”，填写 Google OAuth Client ID、Client Secret、Refresh Token，并可选设置默认目标文件夹 ID，
然后保存并测试连接。Client Secret 与 Refresh Token 加密后保存到 PostgreSQL；重新打开页面不会回显密钥，
留空表示保留现有值。部署环境变量仍可作为初始配置；首次保存到数据库后，该提供者的数据库配置优先。

“云盘管理”可配置和测试云盘凭据，点击对应卡片的“浏览文件”直接读取云端目录，
可切换有权限的共享盘并逐层打开文件夹；“存储任务”管理下载至 `/transfer` 的文件任务。
下载采用 8 MiB Range 分块、MD5 校验、同目录原子发布和任务级恢复文件，不覆盖已有目标。
Drive Workspace 原生文件目前不能导出，云端复制和 changes cursor 尚未接入。
云盘管理支持目录浏览与有权限的个人盘 / 共享盘识别，分享转存仍只支持单文件。
下载完成后仍需管理员自行决定如何移动或入库；Panelio 不会自动删除 Drive 源文件。

### qBittorrent（旧集成兼容）

将 `PANELIO_MEDIA_QB_COMPLETED_ROOT` 设为 `/downloads`，把 qB 的完成目录对应宿主路径以只读方式挂载到 `/downloads`。
qB Web API 返回的 `content_path`
必须与 Panelio 容器中映射后的路径一致；不能只挂载宿主路径而忽略 qB 容器内路径映射。

旧 qB 集成仍支持环境默认值及已有数据库配置，新版云盘页的传输入口改为下文的 MP 内置上传服务。
完成目录必须已经通过 Compose 只读挂载，网页不能扩大容器可访问的文件系统范围。

如果 qB 在另一个 Docker 容器中，把两个容器连接到同一可达网络，并在 `PANELIO_MEDIA_QB_URL`
使用 qB 服务名和 Web API 端口。qB 在宿主机时可使用 `http://host.docker.internal:端口`。
调度中心的“qB 完成文件同步”默认每 30 秒运行，可修改间隔/Cron 或停用；每轮最多新建 500 个文件任务，按 torrent hash + 相对路径去重，
不会因重复扫描占满每轮额度。上传前核对本地大小与修改时间，传输时核对 MD5，Drive 端再核对 ID、大小和 MD5。
成功后保留原种子及下载文件；不自动删除、不改 qB 状态。下载源必须是本地只读挂载目录。

### Telegram Bot

配置 `PANELIO_MEDIA_TG_BOT_TOKEN`、至少 16 个允许字符的 `PANELIO_MEDIA_TG_WEBHOOK_SECRET`，
以及逗号分隔的数字 `PANELIO_MEDIA_TG_CHAT_IDS`。要接收 Webhook，另需配置公开 HTTPS
`PANELIO_MEDIA_PUBLIC_URL` 并让反代把 `/api/v1/integrations/telegram/webhook` 转发到应用。

也可在后台“Telegram Bot”直接填写并加密保存上述凭据；环境变量作为缺少数据库记录时的默认值。
先点“测试已保存配置”确认 Bot 和 allowlist 可读，再点击“注册 Webhook”并在确认框继续。
注册会把当前 Bot Webhook 切换至 Panelio，保留待处理更新；检查结果会显示注册状态和待处理数量。
允许群组/私聊中的 `/status`、`/jobs`、`/start`、`/help` 是只读命令；群组中支持 `/jobs@BotName`。
文件任务完成和最终失败会通过 PostgreSQL 持久通知发件箱发送到 allowlist。Webhook 校验 Telegram secret header，
并按 update ID 去重。Bot 命令不能控制文件、账号或计划任务。

以上操作会访问已配置的 Google、qB、Telegram 服务。不要在生产面板上用测试数据验证；先使用专用 OAuth、测试 qB 和测试群组。
本地自动化测试使用模拟 HTTPS/API 服务，不发送真实消息，也没有验证真实凭据、群组权限或公网回调。

## 媒体库、刮削与 STRM

媒体管理中先新建媒体库，再添加本地来源。“.” 表示容器 `/media` 根目录，`Movies` 等路径
表示其中的子目录；不接受绝对路径、越界路径或媒体根目录外的目录。来源目录保持固定，
变更目录时添加新来源并扫描，确认后停用旧来源。重叠来源共享文件 ID、观看进度和刮削资料。

全量扫描重新核对完整目录；增量扫描同样遍历目录，但只改写新增或变化的记录，按大小和
修改时间判断变化。扫描成功后才处理消失文件，读取失败整次回滚；同路径重新出现保留 ID，
改名按消失与新增处理。尚未实现文件系统事件监听、同大小同时间内容变化检测或大规模压测。
调度中心可分别配置全部已启用本地来源的全量或增量扫描；单来源也可手动执行。

TMDB 默认使用官方 API `https://api.themoviedb.org/3`。部署者在 `.env` 的 `PANELIO_MEDIA_TMDB_TOKEN`
配置 v3 API Key 或 v4 API Read Access Token，再重新创建容器；用户选择“使用部署默认密钥”即可，无需重复填写。
也可在页面选择自定义密钥，加密保存在数据库。切回部署默认值后不会把环境密钥复制进数据库，显式停用仍保持停用。
在“刮削任务”选择媒体库创建任务。影视与季集资料存 PostgreSQL；海报路径保存在数据库，
页面通过面板读取 TMDB 海报，图片缓存开关、容量和过期时间在节点播放设置维护。自动匹配要求唯一的名称/年份结果，
歧义保留待确认，可在文件卡片指定 TMDB ID。人工匹配有版本检查并锁定，自动刮削不覆盖。
搜索缓存一天，作品/单集资料缓存 30 天；请求节流，遇到限流遵守 Retry-After 和共享冷却。
任务可暂停、继续、取消或失败后重试；刮削按已提交媒体项保存进度，扫描重新执行完整事务。

刮削任务页采用任务表格与文件明细两栏：顶部支持状态、存储来源、目录/媒体库名称和任务号搜索，
左侧显示目录任务、入库进度、时间和操作；右侧查看逐个文件或执行日志。手机端点击任务进入明细，
通过“列表”返回。默认每 2 秒刷新，可选择 1–30 秒或暂停刷新；文件明细支持状态/文件名/错误代码
搜索、分页与详情复制。任务列表支持多选暂停、恢复/重试、清理已结束任务记录。

新任务记录等待并发名额、识别文件、查询来源、读取资料、等待入库、匹配/待确认/跳过和失败阶段，
来源失败时记录安全错误代码并继续按顺序回退；重试与暂停、取消也会记录。运行中的明细会先于最终
统计出现，完成统计仅在媒体资料成功提交后更新。明细与日志存 PostgreSQL，刷新/重启后可查看；
旧版本未记录的历史无法补回。尚未分配给工作线程的文件不预先创建子项，右侧数量为已分配的记录。
清理已结束任务会删除对应明细和日志，保留已入库媒体资料、STRM 和播放授权。目录扫描在此显示任务
生命周期与已保存的安全错误信息；逐文件处理阶段针对元数据刮削。自动刷新采用定时请求。

执行日志使用深色等宽字体控制台，按时间顺序显示级别、阶段、完整源路径、文件名和 STRM / NFO
生成路径。“STRM 管理”的任务卡可直接打开控制台；也可在刮削任务的执行日志中展开大窗口。
支持实时跟随、查看更早记录、筛选已加载内容、复制和导出完整日志。鼠标向上滚动会暂停大窗口跟随。
本地源显示容器内路径，Google Drive 显示来源名称、根文件夹 ID 和该来源内路径；生成路径为
数据库 STRM 导出中的逻辑目录，不是宿主机文件。准备与成功分开记录，成功日志与 STRM/NFO 入库
在同一事务提交，事务失败时不留下成功记录。日志不包含播放授权链接或密钥。

STRM 需要在“播放设置 → 播放端口”保存播放公开 HTTPS 地址；留空沿用系统配置或
`PANELIO_MEDIA_PUBLIC_URL`，但该公开地址也须将STRM播放接口转发到6097。
在“STRM 管理”选择媒体库、普通播放账号 ID（见用户管理）与 1–30 天有效期，生成后自动存入
PostgreSQL，无需下载。可勾选“生成前同步刮削”，沿用默认来源顺序或为本次任务单独选择。
后台先补充未匹配资料，再将 STRM 内容及文件名、来源媒体 ID、授权归属和生成记录入库；
已有匹配和人工锁定资料复用，无法唯一匹配的文件保留原名，标为待确认。
任务支持暂停、继续、取消和重试；页面关闭仍继续运行，上游限流沿用共享冷却和重试。

STRM 内容包含本面板专用播放地址，用稳定的 `PANELIO_MEDIA_TRANSFER_KEY` 加密保存，
授权校验仍使用凭证哈希；数据库、传输密钥和配置需要一起备份。普通列表和“查看文件”不返回播放凭证。
有效期从后台生成完成时计算，绑定服务器、媒体库和账号；停用/到期/撤销后拒绝后续请求，
已经发送的媒体内容无法收回，正在进行的请求尚不即时断流。到期后需重新生成授权。

ZIP 只作为可选导出，重复导出复用同一批已保存的 STRM 和授权，不触发刮削或新增授权。
可选保存 NFO 快照并随 ZIP 导出同名 NFO；不下载海报、不写回原媒体目录。
面板自身播放使用数据库中的媒体资料和播放接口，外部 Emby/Jellyfin 如需扫描文件目录，
才需要将导出的 `.strm` / `.nfo` 放入其媒体目录。尚未提供自动落盘或 WebDAV 虚拟目录。
旧版已创建的 ZIP 授权仍可播放/撤销，但没有保存 STRM 内容，需要重新生成才能在数据库管理文件。

STRM 内含专用播放凭证，应妥善保存。反代访问日志也应省略查询串，例如 Nginx 使用
`$request_method $uri $server_protocol`，不要记录含参数的 `$request` 或 `$request_uri`。
反代 Host 使用 `$host`，保留 Range 与原始文件流式响应。当前验证为 HTTP 原文件播放，
尚未完成外部播放器实机、转码及 Emby 协议字幕兼容验收。

## 页面配置与运维

“系统配置”中的站点、媒体刮削、存储与下载、Telegram、节点与播放、访问管控均在同页右侧配置，
左侧分类菜单始终保留。切换分类会保留当前文档内的未提交草稿；离开系统配置或退出登录后清理。
存储连接可直接在右侧编辑，也保留独立云盘管理页的账号弹窗。

“Telegram Bot”可填写 Token、Webhook Secret 和允许的数字 Chat ID，密钥用部署的传输密钥加密。
保存只改变本地配置；“测试已保存配置”读取 Bot/群组权限，“注册 Webhook”才将该 Bot 接收入口指向面板。
公开 HTTPS 地址须已保存，反代保留正确 Host，不允许通过任意转发头绕过域名校验。
存在待发送通知时先完成通知，再更换 Bot 配置，避免通知被转送到其他身份。

“访问管控”设置禁止客户端片段、允许线路标识、禁止来源 CIDR、强制 Range 和每用户活动文件传输上限。
这些规则对普通账号和 STRM 的新请求执行；管理员保留管理与诊断能力。并发单位是文件请求，
播放器可能同时打开多条 Range 请求；当前不提供设备身份、严格月流量配额、限速或即时断流。

“字幕中心”上传 1 MiB 以内 UTF-8 SRT/VTT/ASS 并关联媒体 ID，内容和校验和保存在 PostgreSQL，
可鉴权下载、去重或移除记录。没有自动访问外部字幕服务，也没有写入只读原媒体目录。
“媒体整理”只读列出相同刮削来源及作品/季集的版本候选与最高已收录集数以内的缺集；不会自动删文件，
结果不能当作整季完整性或相同文件内容的证明。

“分享转存”只接收 Google Drive 单文件链接/ID，使用当前 OAuth 权限核对，加入本地下载队列；
不变更远端分享权限，不支持整个分享文件夹或云端复制。“文件运维”只读检查已经挂载的目录。
“系统日志”支持事件代码、级别、组件和时间检索；留存策略只清理运行日志，不删除安全审计和流量记录。
调度中心可配置 qB 完成同步与日志清理的间隔/Cron/启停。数据库保存的配置优先于环境默认值；
数据库清空或停用的集成不会因重启而自动重新启用。

## 刮削来源与 Google 播放

“系统配置 → 媒体与刮削”可设置 TMDB、TVDB、豆瓣兼容接口与本地 NFO。
默认仍为 TMDB；单选只查询该来源，多选按上下箭头设置的顺序回退，找到唯一匹配后停止。
“新建刮削任务”可覆盖本次任务的来源和顺序；没有配置的来源不能提交。
歧义留待人工确认，限流遵守 Retry-After 并缓存冷却，搜索结果缓存一天，匹配资料存 PostgreSQL。
不同来源的资源 ID 分开保存，TMDB 手动匹配入口继续只接受真正的 TMDB ID。

- TMDB 页面使用官方 API，兼容 v3 API Key（api_key）和 v4 读取访问令牌（Bearer）。
  部署 API 基址仍支持 HTTPS；官方根域名会补全 `/3`，误填 `api.tmdb.org` 会归一到官方地址。
  地址不包含 `/search`、查询参数或凭据；TLS 证书正常校验，凭据不跟随重定向。
  测试结果在表单内区分 DNS、超时、证书、认证、路径和限流；密钥不会回显。
- TVDB 使用自己的官方 v4 API Key 及按账号授权要求提供的订阅 PIN；默认
  `https://api4.thetvdb.com/v4`。通过 `/login` 取得 Bearer token，再查询电影、剧集和单集。
- 豆瓣需要运营者提供有访问权限的 HTTPS 兼容接口；未内置匿名抓取或未经核验的第三方地址。
  Token 可选，设置时通过 `Authorization: Bearer` 发送。接口契约：
  `GET /movie/search?q=名称&count=50` 返回
  `{"subjects":[{"id":"123","title":"片名","original_title":"原名","year":"2024","type":"movie"}]}`；
  `GET /movie/subject/123` 返回
  `{"id":"123","title":"片名","type":"movie","summary":"简介","year":"2024","genres":["剧情"]}`。
  `type` 必须为 `movie` 或 `tv`，ID 为正整数的字符串。没有可用接口不代表已接通豆瓣官方服务。
- NFO 读取只读媒体挂载内同名 `.nfo`，电影也尝试同目录的 `movie.nfo`；
  支持 `movie` 与带明确季集的 `episodedetails`，读取标题、简介、类型和外部 ID。
  单个文件最多 1 MiB，拒绝 DTD/外部实体；不执行 NFO 中的 URL、不自动写回原文件。
  此来源仅处理本地旁挂 NFO，Google 云端 NFO 尚不下载解析。

Google Drive 在“云盘管理”保存 OAuth Client ID / Secret / Refresh Token 后，
点击“识别个人盘 / 共享盘”核对当前目录和有权限的共享盘。个人空间、共享云端硬盘与他人共享目录
分开识别；无法确定所有者时显示待确认。媒体库来源填写文件夹 ID，可使用共享盘的根 ID 或子目录 ID。
共享盘扫描使用 `corpora=drive` 及 `driveId`；扫描遇到不完整搜索或权限错误时保留原有索引。
当前“增量”仍遍历目录并对账，尚未接入 Drive Changes API，不能作为低调用量变更游标扫描。

云端文件扫描入库后，原生/Emby 兼容路由可通过服务端 OAuth 分块代理读取原始视频；
不要求先下载整个文件，也不创建操作系统 FUSE 挂载，不是 302 直连。
同一媒体库可导出 STRM，STRM 访问继续经过面板的授权、线路规则与流量统计。
本地模拟验证覆盖 Range / HEAD / 上游拒绝 / STRM 撤销与 Google 文件名自动刮削；
真实账号权限、配额、带宽及具体播放器解码能力仍需真实环境联调，无转码兜底。

## MP 整理文件上传与媒体库闭环

“云盘管理 → 传输服务”是面板内置的上传服务。MoviePilot 负责整理文件，Panelio 读取整理完成目录，
按原文件夹层级上传视频、NFO、海报和字幕到已接入的 Google Drive；本地原文件保留。
qB 的旧集成仍可供已有任务使用，MP 上传流程不依赖 qB Web API。

将 MP 的整理输出目录只读挂载到面板容器 `/organized`，并设置启动项：

```dotenv
PANELIO_MEDIA_ORGANIZED_ROOT=/organized
```

1Panel 编排默认使用 `/opt/panel-go/panelio/organized:/organized:ro`；如果 MP 整理文件在别处，
把冒号左侧改成实际整理目录。修改挂载与 `.env` 后重新创建面板容器。
在“上传设置”选择整理目录内的相对路径、目标 Google 文件夹、同时上传文件数（1–64）与稳定等待时间。
空的目标 ID 使用 Google 连接的默认文件夹。开启自动上传后每 30 秒扫描；也可手动“扫描整理目录”。
文件须在连续观察中保持大小和修改时间不变，且达到稳定等待时间，才创建去重上传任务；
尚未稳定的文件会在后续扫描中继续检查。分块上传可续传，成功后校验远端大小与 MD5。
可从上传队列暂停、继续或重试。修改并发作用于后续任务，已运行任务完成后释放占用。

媒体库管理与 Emby 客户端使用同一套库和媒体记录：

1. 新建媒体库时选择本地磁盘或 Google Drive，点击“浏览存储目录”选择实际目录；Google 选择器显示个人盘与共享盘。
2. 每个库可以单独全量/增量扫库，也可“扫描全部媒体库”。重复提交会跳过已有扫描任务的来源。
3. 扫描后在该库“生成 STRM”，后台保存播放入口到 PostgreSQL；可随后单独“刮削媒体库”，或选择生成前同步刮削。
4. 用户使用 Emby 客户端，通过面板配置的可达节点线路地址登录，看到同名的启用媒体库和刮削资料，播放读取对应的本地或云盘原文件。

新建的空库也会出现在 Emby 库列表中；停用的库及其独有媒体不再提供给用户。
STRM 使用稳定媒体 ID，生成后补充刮削资料不要求重建播放入口。STRM 的专用播放授权仍按账号、库和有效期校验。
节点地址必须实际转发到此面板的 Emby 兼容接口；仅添加线路记录不会自动部署反向代理。

### 云盘扫描与媒体工作台

云盘扫描已取消原来的 500 个目录、10000 个视频和 32 层深度上限；使用迭代目录队列、文件夹 ID 去重、
分页与每批 256 条临时索引写入。只有完整扫描成功后才更新媒体可用状态；中途失败保留原有正式索引。
普通云盘扫描不再使用固定的 30 分钟任务时限，可通过任务暂停/取消或服务关闭中断。
当前扫描仍为一次完整事务，失败或重启后从根目录重扫，不宣称持久断点续扫。

新失败任务会保存安全错误代码、失败阶段、文件夹 ID 和适用的 PostgreSQL SQLSTATE，并输出到容器日志。
旧的 `execution_failed` 记录没有保留原始异常，无法事后恢复原因；取消后的任务应重新提交扫描。
云盘目录读取与 TMDB 刮削相互独立，TMDB 连接失败不会直接导致目录扫描失败。

媒体管理按媒体库导航、内容/来源页签、封面/列表视图、搜索/类型/排序和详情弹窗组织；
默认遵循已扫描来源的真实文件夹层级：云盘账号 / 本地磁盘 → 媒体库来源目录 → 一级目录 → 二级目录 → 作品与季集文件。
同一 TMDB ID 位于不同目录时保留各自文件夹，不跨路径合并。文件夹只有一种已匹配身份时使用其海报和简介；
多作品的分类目录保留目录外观。未刮削目录也可浏览，资料需通过 TMDB / NFO 刮削补充。
左栏标出云盘、媒体库和来源，主区提供完整面包屑；媒体库任务菜单用于全库扫描/刮削/STRM，
“刮削当前目录”“刮削此文件夹”包含下级目录，“刮削此文件”仅处理一个文件，弹窗显示实际所属库与路径。
目录与单文件任务提交时固定文件集合，后续新文件入库不会扩张已有任务；仍保留并发1–20及人工锁定保护。
这里只浏览已扫描的媒体索引；查看未扫描文件或原盘全部文件请使用云盘管理中的浏览入口。
媒体整理按规则栏、作品分组和版本详情组织，支持媒体库范围、版本推荐和已收录范围内的缺集检查。
整理仍为只读预览，处理队列与真实删除尚未接入，不会因选择推荐版本而删除存储文件。

### 管理页面排版

侧边栏的 19 个页面按 YiYi 参考页面统一布局：概况指标、分类导航、筛选工具栏、内容表格、
详情与编辑弹窗共用紧凑样式。媒体、整理、云盘、报表、节点与刮削保留各自的工作区结构；
字幕和文件运维使用左侧资源/目录导航，分享转存使用解析与本次会话记录双栏，
调度中心提供任务分类、状态筛选和最近 100 条全局执行流水。

访问管控分为播放器流量看板和规则配置；看板统计成功媒体请求、用户与发送字节，
规则仍使用现有 User-Agent 禁止片段、线路、来源网段、Range 与并发策略。
系统日志提供组件导航、级别/代码筛选、复制和导出当前页；刮削与 STRM 的完整执行日志
仍在对应任务的控制台中查看。传输详情显示上传或下载任务的实际目标相对路径。

系统配置保留站点、媒体刮削、Telegram 分类，并可搜索当前分类字段；云盘与节点仍从各自侧边栏入口管理。
求片订阅、用户种子、网盘 302 与策略模板目前只有布局和能力说明，未接入的操作明确停用；
不会生成示例运营数据。分享解析历史仅保留本次登录会话，不代表文件已下载成功。
网页用户门户尚未开放，Emby 客户端的登录、媒体库浏览和播放可使用已有节点接入。

## 文件缓存、图片缓存与技术探测

在“节点与分流 → 播放设置”分别维护 VFS、图片和元数据探测。缓存根目录由启动变量
`PANELIO_MEDIA_CACHE_ROOT=/cache` 指定，Compose 映射到 `/opt/panel-go/panelio/cache`，应用用户65532需可写。
升级到本版本必须运行数据库迁移至schema19，并增加此挂载；已有媒体、PG及传输目录保持原位置。

VFS 默认关闭；启用后云盘视频按8 MiB对齐分块缓存，支持重复和交叠Range请求，文件大小、修改时间或MD5变化后使用新缓存。
默认容量1024 MiB、有效期24小时；支持64–1048576 MiB、1–8760小时。文件鉴权、线路与并发规则仍先于缓存读取。
同块请求在进程内合并，写入临时文件后原子发布；服务间使用数据库锁串行执行容量清理。缓存写入失败时继续返回已读取的原始数据。

图片缓存默认启用，默认256 MiB、30天；支持16–10240 MiB、1–365天。面板和Emby图片接口使用固定TMDB图片域名，
不会接受任意外部图片网址。缓存有服务器隔离、每分钟过期/容量清理、占用统计和手动清理；清理不删除源文件。

技术探测默认关闭。启用后可设播放时自动提交、并发1–4、超时5–60秒，文件详情也可单独提交或重新探测。
后台队列持久保存，FFprobe识别时长、分辨率、视频/音频编码、声道、采样率和语言并写回媒体索引与Emby响应。
文件版本变化或所有权失效时不写回旧结果；失败只保存安全代码，不输出原始FFprobe日志。
云盘探测经临时本机Range入口读取，OAuth凭据不会传入命令参数，单次最多读取64 MiB；探测失败不阻断原始直接播放。
探测不是转码服务，不改变源视频；特殊格式或超大索引无法在预算内识别时可显示探测失败。

## 播放报表

播放报表按 YiYi 参考页的结构提供时间筛选、六项指标、独立的播放/流量/会话并发趋势、
播放时段热力图、活跃用户与热门内容榜、不活跃用户分页和设备/客户端表格。
支持今天、昨天、近 24 小时、7/30/90 天和自定义日期，以及小时/日/周/月粒度；以北京时间统计，
自定义范围最多 366 天，按小时最多 31 天。

播放次数、活跃用户、内容和设备来自 Emby 客户端实际上报的播放会话；媒体 HTTP 分块请求不会增加播放次数。
流量来自面板实际发送的媒体字节，会话并发按已记录的起止区间计算。当前尚未采集有效观看时长，
总观看时长、人均观看和时长热力图明确显示待采集；不以播放位置或会话存续时间冒充观看时长。
热力图最多展示最近 14 个有记录的日期，榜单为本期前 20 项，不活跃列表最多 100 个设置了有效期的账号。
