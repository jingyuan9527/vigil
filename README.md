<div align="center">

<img src="docs/logo.svg" width="110" alt="vigil logo" />

# vigil

_应用名 Vigil · Docker 镜像监控_

**🐳 Docker 镜像更新监控与通知 —— 单容器、单端口、开箱即用**

[![License](https://img.shields.io/github/license/jingyuan9527/vigil)](LICENSE)
[![Release](https://img.shields.io/github/v/tag/jingyuan9527/vigil)](https://github.com/jingyuan9527/vigil/tags)
[![CI](https://img.shields.io/github/actions/workflow/status/jingyuan9527/vigil/build.yml?branch=main)](https://github.com/jingyuan9527/vigil/actions/workflows/build.yml)
[![Go](https://img.shields.io/github/go-mod/go-version/jingyuan9527/vigil?filename=backend%2Fgo.mod)](backend/go.mod)
[![Stars](https://img.shields.io/github/stars/jingyuan9527/vigil?style=social)](https://github.com/jingyuan9527/vigil/stargazers)

![Go](https://img.shields.io/badge/Go-1.25-00ADD8?logo=go&logoColor=white)
![React](https://img.shields.io/badge/React-18-61DAFB?logo=react&logoColor=white)
![Vite](https://img.shields.io/badge/Vite-5-646CFF?logo=vite&logoColor=white)
![Tailwind CSS](https://img.shields.io/badge/Tailwind_CSS-3.4-06B6D4?logo=tailwindcss&logoColor=white)
![SQLite](https://img.shields.io/badge/SQLite-3-003B57?logo=sqlite&logoColor=white)
![Docker](https://img.shields.io/badge/Docker-amd64%20%7C%20arm64-2496ED?logo=docker&logoColor=white)
![GHCR](https://img.shields.io/badge/ghcr.io-jingyuan9527%2Fvigil-2088FF?logo=github&logoColor=white)

</div>

一个参考 [diun](https://github.com/crazy-max/diun) 与 [wud (What's Up Docker)](https://github.com/fmartinou/whats-up-docker) 的 Docker 镜像更新监控工具：自动采集本机镜像（或手动添加监控项），比对注册表摘要与新版本标签，发现更新第一时间推送提醒（站内 + 多渠道）。

**特性一览**

- 🔍 **两种检测模式自动分配**：浮动标签（`latest` 等）追踪摘要变化；版本号标签（如 `8.4.5`）额外监视仓库的新版本 tag（如锁定 `8.4.5` 而仓库已有 `26`）
- 🔔 **两级通知**：「有更新」（当前 tag 内容变更）与「可选更新」（出现更高的独立版本 tag），支持**多推送渠道**并行（钉钉 / 企业微信 / 飞书 / Telegram / 通用 Webhook）
- 🤖 **容器自动更新（可选）**：按精确容器名勾选目标，每个容器可选「仅通知」或「自动更新」；未勾选也可手动「立即更新」；复用扫描计划，自动拉取、重建、健康检查与失败回滚
- 🖥️ **开箱即用的 Web UI**：单容器、单端口（54321）部署，仪表盘 / 容器 / 镜像 / 通知 / 设置
- 🔐 **账号认证**：JWT httpOnly Cookie + 登录限流；SQLite 持久化，数据不出本机
- 🧱 **多架构镜像**：GitHub Actions 自动构建 `linux/amd64` 与 `linux/arm64`，x86 服务器与树莓派均可直接拉取

## 界面预览

| 仪表盘 | 通知 |
|---|---|
| ![](docs/screenshots/dashboard.png) | ![](docs/screenshots/notifications.png) |

| 镜像 | 容器 |
|---|---|
| ![](docs/screenshots/images.png) | ![](docs/screenshots/compare.png) |

---

## 快速开始

> 唯一依赖是一个 Docker 环境（本机、NAS、树莓派均可），唯一端口 **54321**。

### 方式一：GHCR 预构建镜像（推荐）

镜像由 GitHub Actions 自动构建并发布到 GitHub Container Registry，已包含 `linux/amd64` 与 `linux/arm64` 双架构，无需本地编译，Docker 会自动匹配宿主架构。

`docker run` 一键启动：

```bash
docker run -d --name vigil \
  -p 54321:54321 \
  -v /var/run/docker.sock:/var/run/docker.sock \
  -v dockmon-data:/data \
  --restart unless-stopped \
  ghcr.io/jingyuan9527/vigil:latest
```

或使用预置的 compose 文件（仅拉取镜像、不构建）：

```bash
docker compose -f docker-compose.ghcr.yml up -d
```

启动后访问 `http://localhost:54321`：

- 首次使用会引导**初始化管理员账号**；也可用 `ADMIN_USER` / `ADMIN_PASSWORD` 环境变量免交互创建。
- 挂载 `docker.sock` 后会自动监控本机所有带 tag 的镜像；未挂载（或无 Docker 守护进程）时也可通过 `WATCH` 变量或页面「添加监控」监视任意注册表镜像。
- 需要容器自动更新时，`docker.sock` 必须可写（默认挂载即可）。Vigil 只会重建你在「容器」页勾选并设为 `auto` 的容器，且会跳过自身容器。
- 内置演示监控列表（nginx / redis / postgres 等）**默认关闭**，部署后即是纯净环境；需要演示数据可在设置页开启，或用 `DISABLE_DEFAULT_WATCH=0` 启用。

### 方式二：源码构建

```bash
git clone https://github.com/jingyuan9527/vigil.git
cd vigil
docker compose up -d --build
# 访问 http://localhost:54321
```

### 方式三：本地开发

```bash
# 后端（默认 54321 端口）
cd backend && go run ./cmd/server

# 前端（另开终端，Vite 将 /api 代理到 54321）
cd frontend && npm install && npm run dev
# 访问 http://localhost:5173
```

---

## 工作原理

```
┌──────────────────────────────────────────────────────────┐
│                       Docker 容器                          │
│                                                            │
│   React + Tailwind 静态资源  ──┐                           │
│                                │  54321 (单端口同源)        │
│   Go HTTP Server  ─────────────┤                           │
│     ├─ /api/*    REST 接口      │                           │
│     ├─ /*        前端 SPA        │                           │
│     ├─ scanner   采集+检测+通知   │                           │
│     ├─ updater   容器重建+回滚    │                           │
│     ├─ registry  注册表摘要比对   │                           │
│     └─ store     SQLite 持久化   │                           │
└───────────────┬────────────────┘                           │
                │ 挂载 /var/run/docker.sock                  │
                ▼                                            │
        Docker 守护进程 / 注册表                               │
```

每个扫描周期（启动时立即执行一次）分三步：

1. **采集**：通过 Docker Engine API 读取本机全部带 tag 镜像及其摘要，合并 `WATCH` / 手动添加的纯远端监控项。
2. **检测**：向注册表（Docker Hub / GHCR / 私有 registry）查询当前 tag 的 manifest 摘要与本地比对；Pin-Watch 模式额外巡检仓库完整 tag 列表。
3. **通知**：当前 tag 摘要变化 → 「有更新」；仓库出现更高的新版本 tag → 「可选更新」；站内通知 + 所有启用渠道推送（钉钉 / 企微 / 飞书 / Telegram / 通用 Webhook），并记录版本时间线。

若配置了 `auto` 模式的容器目标，**定时/手动扫描周期会先执行容器更新，再执行镜像检测**：更新成功后镜像已是新摘要，避免先报「有更新」又立刻重建造成重复提醒；更新失败则旧镜像仍在，随后的镜像扫描仍会报告可更新。进程启动首扫与 `force=1` 强制扫描不执行自动更新（前者避免重启即重建，后者保持「重新广播」语义）。

---

## 检测模式与通知边界

每个镜像有两种检测模式，默认按 tag 自动识别（可在镜像页手动覆写）：

### Digest-Only（仅校验当前标签摘要）
- 默认分配给浮动标签（`latest` / `nightly` / `dev` / `canary` / `beta`）及其它非版本号 tag。
- 只查当前 tag 的远端摘要是否变化 → 变化即发「有更新」告警。
- **不拉取仓库全部 tag 列表，不通知别的新版本。**

### Pin-Watch（锁定版本 + 监视新标签）
- 默认分配给数字版本号 tag（如 `8.4.5`、`v3.9`、`1.2.3-alpine`）。
- 仍对比当前 tag 摘要（用于状态与版本时间线），但**锁定 tag 被仓库覆盖时不发告警**。
- 额外巡检仓库完整 tag 列表，出现从未见过的版本 tag → 每个 tag 发一条「可选更新」通知（每个 tag 仅一次）。
- 首巡会把当时已存在的全部 tag 记为已见基线（不通知）；这些「基线吞掉」的更高版本可由**强制扫描**按版本号比对找回。

### 通知类型与防抖
- `update`（强提醒）：当前标签内容变更；同一摘要常规扫描只通知一次，**强制扫描除外**（重新广播时再次通知）。
- `new-tag`（弱提醒）：仓库出现全新版本 tag（仅 Pin-Watch）；每个 tag 仅通知一次，首扫建立基线不刷屏，**强制扫描除外**。
- **目标达成即自动已读**：常规扫描发现提醒已被事实解决——「可选更新」在本地已运行推荐版本（tag 同名、本地版本号不低于推荐版本，或本地任一 tag 的摘要就是推荐版本的摘要，覆盖升级到别名 tag / 更高版本 / `latest` 的情况）；「有更新」在本地镜像已升级到该提醒的摘要、升级后已跨过的更早历史提醒（浮动 tag 被上游反复重推时同一引用会积累多条摘要记录）、或本地与当前远端已一致（拉取发生在两轮扫描之间，最新摘要 Vigil 尚未通知过）——对应未读通知自动转为已读（保留在列表可查，不再计入未读角标）；强制扫描不执行此消化，保证「找回提醒」语义完整。
- 未读通知永不自动删除；已读通知每次扫描后自动裁剪至最近 500 条，也可在通知页手动「清空已读」。
- 已读/清空仅影响界面展示，不影响去重基线。

### 强制扫描（「全部重新扫描」）
语义为**重新广播**：无视去重与已读，把所有镜像当成从未通知过来重新判定差异，每次触发都会再次通知（系统 + 全部渠道），适合运维复盘或清空已读后找回提醒。
- 本地镜像：本地摘要 ≠ 远端摘要即重新广播。
- 纯远端监控：以版本时间线中最早记录的摘要为基线，仅当与当前远端不同才重新广播。
- Pin-Watch 镜像：按版本号比对仓库 tag 列表，存在比锁定 tag 更高的版本 → 重播最新的一个「可选更新」通知（含首巡基线吞掉的更高版本，如锁定 `8.4.5` 而仓库已有 `26`）；仓库无更高版本时不重播。
- 被忽略的镜像跳过全部检测，不产生任何通知。

---

## 容器自动更新（可选）

Vigil 在镜像监控之上提供容器级更新能力，语义参考 [Watchtower](https://github.com/nicholas-fedor/watchtower)，但默认更保守：

- **目标选择**：在「容器」页从 Docker 实时容器列表勾选，按**精确容器名**匹配；不支持正则、标签或 scope。
- **双模式**：每个目标默认「仅通知」（沿用镜像监控通知）；显式切换「自动更新」后才会重建容器。
- **手动更新**：「立即更新」不依赖目标勾选与模式，任何运行中的非自身容器都可手动重建（需 Docker 可写且当前没有扫描/更新在进行中）；勾选只决定后续扫描是否按策略自动处理。弹窗可勾选**强制拉取镜像**，忽略「本地已是最新 / 拉取后镜像未变化」两道判定，无条件重新拉取并重建容器（Docker 仍会复用已存在的层，不会重复下载）。
- **调度复用**：「设置 → 扫描计划」里的间隔 / 每天 / 每周 / 每月 / 自定义 Cron 同时驱动镜像检测与容器更新，没有独立定时器；启动首扫和强制扫描不更新。
- **串行执行**：一次只更新一个容器；单个容器失败只记录历史并继续，不阻断后续容器与镜像扫描。
- **更新流程**：比对本地 `RepoDigests` 与远端 manifest → 拉取镜像 → 停止旧容器 → 改名备份 → 用原配置创建新容器 → 启动 → 健康检查 → 删除备份 → 可选清理旧镜像。
- **失败回滚**：创建、启动或健康检查失败时删除新容器、把旧容器改回原名并重新启动；回滚失败会推送「未完成，请人工检查」告警，并在记录里带上备份容器名。
- **启动对账**：若进程在「停止/改名」后退出，下次启动会扫描 `<原名>-vigil-old-<时间戳>` 备份容器。仅当该容器在更新记录里仍有未完成的 `running` 行时才介入（删除占名的失败新容器、把备份改回原名并启动、把记录收尾为 `rolled-back`）；没有中断记录时只记录告警、保留备份等人工处理，避免重启时误删用户后来手动停止的容器并回滚一次正常更新。
- **拉取校验**：拉取后的本地摘要必须与 registry 判定时的摘要一致，否则按 `verify` 失败处理，不重建容器（防止镜像代理滞后/供应链替换）。
- **安全跳过**：Vigil 自身容器、非运行容器、`AutoRemove=true`、`container:` 网络/进程/IPC 命名空间、digest-pinned 镜像、名称超过 90 字符（无法安全生成备份名）的容器不会被自动重建。跳过时会在「更新记录」里留一条 `skipped` 并写明原因（同一容器当天同一原因去重）；手动「立即更新」会在返回 202 之前同步预检，直接以 409 返回可读原因。自身容器 ID 只从 cgroup 或容器 hostname（12/64 位十六进制）识别，不再猜测 `mountinfo`（overlay2 层 ID 与容器 ID 无关）；识别不到时自动更新整体 fail-closed 禁用，避免误停自己。
- **静态 IP 重建**：容器显式固定了地址（`NetworkSettings.Networks[].IPAMConfig`）时，重建前先 `POST /networks/{id}/disconnect` 释放旧端点的地址（停止和改名都不会释放），再用同一 `IPAMConfig`/`MacAddress`/别名创建新容器。为避免地址冲突，断开的是**所有非默认网络**而不只是静态 IP 端点（小地址池、macvlan/ipvlan、端点 `DriverOpts` 都可能撞上旧端点），端点快照写入 `container_network_stash`：进程在「断开」与「重接」之间退出时，启动对账凭快照把备份容器接回原网络与地址；回滚同样按快照重接。若固定地址已被其它容器抢占，退回动态 IP 并在更新记录里标注降级，避免旧容器「起来了但没网络」；仍有端点接不回去时快照会保留下来，供人工按它重接。
- **重建期间的三个保险**：① 新容器带 `io.vigil.upgrade.original-id` 标签记录它替换的旧容器 ID，任何按名删除（创建响应丢失的补偿、启动对账）都只删带该标签的容器，不会误删更新窗口里人手创建的同名容器；② 无 healthcheck 的容器要连续观察 10 秒，要求 `RestartCount` 与 `StartedAt` 不变——配了 `restart: always` 的容器崩溃会被 daemon 立刻拉起，只看「是否 running」会把崩溃循环当成成功；③ 启动失败/健康检查失败时把新容器最后几行日志写进更新记录，不用再手工 `docker logs`。
- **网络与卷**：重建时保留用户显式固定的 MAC（依赖 DHCP 静态租约的网络不会漂移）、自定义 hostname、网络别名、端点 `Links`/`DriverOpts`/`GwPriority` 与命名/匿名卷；静态 IP 会被断网重绑后复用，容器 IP 在其它情况下可能变化。
- **通知与记录**：成功、失败、回滚、安全跳过都写入「更新记录」；检查/拉取阶段失败只留痕，不推送高优先级告警，避免 registry 故障时刷屏。旧镜像清理是全局开关，默认关闭，仍被其它 tag 引用时不会删除。

> 第一版仅支持公开/匿名可拉取的镜像；私有仓库拉取依赖 Docker 守护进程侧已有凭据（`REGISTRY_MIRROR` 只影响 Vigil 的摘要检测，不会改变 `docker pull` 的目标）。Docker socket 具备宿主机 root 等价权限，请只在可信环境开启写能力。

---

## 核心页面

- **仪表盘**：监控总览（已是最新 / 有更新 / 未读）与状态分布、最近更新动态、扫描信息一览。
- **镜像**：有更新的排在前；「镜像概览」统计卡即状态筛选入口（点击切换、再点取消，零计数自动隐藏），支持搜索与分页（每页条数随窗口高度自适应，整页与分页条同屏可见）；每张卡片可切换检测模式、忽略/恢复、移除，或进入详情。
- **容器**：按状态智能排序（有更新优先，可切名称 / 最近更新），按名称搜索 Docker 容器并分页，勾选监控目标并选择「仅通知 / 自动更新」；任意运行中的容器无需勾选即可手动「立即更新」——弹窗中可修改目标镜像标签（默认当前标签，也可切换为完整镜像引用）、勾选「强制拉取镜像」，并展示最近 50 条更新记录。
- **通知**：按「有更新 / 可选更新」分组独立展示，支持未读过滤、单条/全部已读、清空已读与「全部重新扫描」（二次确认后会重新广播通知，含全部渠道）。
- **设置**：分「基础 / 通知渠道 / MCP 接入」三类标签页。基础页在线调整扫描计划（按间隔 / 按日历，含每天、每周、每月与自定义 Cron，带下次运行预览）、演示列表、更新后的旧镜像清理、http 注册表与注册表镜像；改动只在有未保存内容时出现底部保存条，保存后即时生效并持久化（重启保留）。通知渠道支持多类型增删改、启用/停用与单渠道连通性测试。

| 设置（通知渠道等运行时参数） | 登录（首次访问初始化管理员） |
|---|---|
| ![](docs/screenshots/settings.png) | ![](docs/screenshots/login.png) |

---

## 配置（环境变量）

| 变量 | 默认值 | 说明 |
|------|--------|------|
| `PORT` | `54321` | 对外服务端口 |
| `DB_PATH` | `/data/monitor.db` | SQLite 数据库路径 |
| `STATIC_DIR` | `./static` | 前端静态资源目录 |
| `DOCKER_HOST` | `unix:///var/run/docker.sock` | Docker 守护进程地址（`unix://` / `tcp://`） |
| `TZ` | `UTC` | 容器时区（如 `Asia/Shanghai`），影响扫描记录与通知中的时间显示 |
| `SCAN_INTERVAL` | `3600` | 周期扫描间隔（秒）；设为 `0` 关闭周期扫描（仍可手动触发），最小 30 |
| `REGISTRY_INSECURE` | `false` | 是否允许 `http` 注册表 |
| `REGISTRY_MIRROR` | 空 | 注册表镜像主机（非空时所有 manifest/tag 请求改发该主机，用于私有仓库/加速） |
| `WATCH` | 空 | 额外监控的镜像引用，逗号分隔（如 `nginx:latest,redis:7`） |
| `DISABLE_DEFAULT_WATCH` | `true` | 内置演示监控列表（nginx / redis / postgres 等）默认关闭；设为 `0`（或 `false`）启用演示数据 |
| `ADMIN_USER` / `ADMIN_PASSWORD` | 空 | 首次部署自动创建管理员（两者需同时设置，密码至少 6 位） |
| `JWT_SECRET` | 空 | JWT 签名密钥；不设置则自动生成并持久化到数据库 |
| `DINGTALK_WEBHOOK` | 空 | 钉钉机器人 Webhook；**仅作为首次启动把钉钉迁移为「通知渠道」的初值**，此后在页面「设置 → 通知渠道」统一管理 |
| `DINGTALK_SECRET` | 空 | 钉钉机器人加签密钥（机器人开启「加签」安全设置时填写），随迁移一并写入渠道 |

> 扫描间隔、演示列表、http 注册表、注册表镜像这四项**也可在页面「设置」中直接修改**，保存后即时生效并持久化到数据库，重启后仍然保留；环境变量仅作为首次启动的初值。通知渠道则由页面「设置 → 通知渠道」独立管理（`DINGTALK_*` 环境变量只做一次性的迁移初值）。

---

## REST API

| 方法 | 路径 | 说明 |
|------|------|------|
| GET | `/api/health` | 健康检查 |
| GET | `/api/auth/check` | 是否需要初始化设置 + 当前是否已认证 |
| POST | `/api/auth/setup` | 首次部署设置管理员账号（成功后写入登录 cookie） |
| POST | `/api/auth/login` | 登录（成功后写入登录 cookie） |
| POST | `/api/auth/logout` | 登出（清除登录 cookie） |
| GET | `/api/stats` | 仪表盘统计 |
| GET | `/api/images?status=` | 镜像（可按状态过滤） |
| POST | `/api/images` | 新增手动监控 `{ "reference": "nginx:latest" }` |
| GET | `/api/images/:id` | 镜像详情（含版本时间线、可用 tag） |
| DELETE | `/api/images/:id` | 移除监控 |
| PUT | `/api/images/:id/mode` | 设置检测模式覆写 `{ "mode": "auto" \| "digest-only" \| "pin-watch" }` |
| PUT | `/api/images/:id/ignored` | 忽略 / 恢复提醒 |
| POST | `/api/scan?force=1` | 立即扫描；`force=1` 为强制扫描（重新广播所有差异，每次触发都会再次通知） |
| GET | `/api/scans` | 扫描历史 |
| GET | `/api/notifications?unread=1` | 通知列表（支持 `cursor` 翻页） |
| POST | `/api/notifications/:id/read` | 标记单条已读 |
| POST | `/api/notifications/read-all` | 全部已读 |
| POST | `/api/notifications/clear-read` | 清空全部已读通知（未读不受影响） |
| GET | `/api/containers` | Docker 容器 + 已保存目标 + 最近更新记录；Docker 不可达时 `docker_available=false` |
| PUT | `/api/containers/targets` | 整体替换容器目标 `{ "targets": [{ "name": "nginx", "mode": "notify" \| "auto" }] }` |
| POST | `/api/containers/:name/update` | 手动更新单个容器（异步；扫描/更新进行中返回 409）。可选请求体 `{ "image": "nginx:1.27", "force_pull": true }`：`image` 指定目标镜像引用（缺省沿用当前引用），`force_pull` 跳过「已是最新 / 镜像未变化」判定，强制拉取并重建 |
| GET | `/api/container-updates?limit=50` | 容器更新记录（1–200 条） |
| GET / PUT | `/api/settings` | 读取 / 更新运行时设置（持久化并即时生效） |
| GET | `/api/channels` | 通知渠道列表（含插件式渠道类型） |
| POST | `/api/channels` | 新增通知渠道 `{ "kind", "name", "enabled", "config": {...} }`（kind：`dingtalk` / `wecom` / `feishu` / `telegram` / `webhook`） |
| GET / PUT / DELETE | `/api/channels/:id` | 读取 / 更新 / 删除单条渠道 |
| POST | `/api/channels/:id/test` | 向指定渠道发送测试消息 |
| POST | `/api/dingtalk/test` | 测试钉钉连通性（旧接口保留：可携带 `webhook/secret`，缺省用渠道表中首条启用的钉钉渠道） |
| GET | `/api/mcp/keys` | MCP API Key 列表（仅元数据：名称、前缀、使用时间） |
| POST | `/api/mcp/keys` | 生成 API Key `{ "name": "..." }`（响应中的明文密钥仅此一次返回） |
| DELETE | `/api/mcp/keys/:id` | 吊销 API Key（立即生效） |
| POST | `/mcp` | MCP Streamable HTTP 端点（`Authorization: Bearer <API Key>`，无状态单帧响应） |

> **认证与安全**：JWT 通过 `httpOnly` cookie（`SameSite=Lax`）下发，前端 JS 不接触令牌，降低 XSS 窃取风险；跨站请求不携带 cookie，天然抵御 CSRF。登录/初始化接口按 IP 限流：连续 5 次失败锁定 15 分钟。
>
> **扫描并发**：同一时刻只允许一次扫描周期执行（定时、手动、添加镜像并发触发时后到者跳过），重复触发 `/api/scan` 返回 `"result": "scan already running"`；`/api/scans` 返回 `cycle_running` 与 `auto_update_running` 供前端轮询整个「更新 + 扫描」周期。

---

## MCP（AI 助手接入）

Vigil 内置 MCP（Model Context Protocol）服务器，提供 stdio 与 HTTP 两种形态，供 Claude Desktop、CodeBuddy 等 AI 助手直接查询监控状态与执行标记操作：

```bash
# 形态一：stdio（本机进程，无需鉴权；数据库路径沿用 DB_PATH）
vigil mcp   # 源码运行：go run ./cmd/server mcp

# 形态二：HTTP —— Web 服务同端口挂载无状态端点 /mcp，
# 在页面「设置 → MCP 接入」生成 API Key 后携带 Bearer 头访问
#   POST http://your-server:54321/mcp
#   Authorization: Bearer vigil_mcp_xxx
```

| 工具 | 类型 | 说明 |
|------|------|------|
| `list_images` | 只读 | 镜像（可按更新状态过滤） |
| `get_image` | 只读 | 镜像详情（摘要对比 + 版本时间线） |
| `list_notifications` | 只读 | 通知列表（未读过滤 + 游标翻页） |
| `get_stats` | 只读 | 仪表盘统计 |
| `add_ignore` / `remove_ignore` | 标记 | 忽略 / 恢复某镜像的更新提醒（支持 `id` 或 `reference` 定位） |
| `mark_notifications_read` | 标记 | 标记通知已读（单条或全部） |

安全边界：仅只读与标记两类操作，不暴露渠道配置、认证、删除等管理能力；HTTP 端点的 API Key 只在生成时展示一次（库内仅存哈希），吊销立即生效。配置示例见 [docs/mcp.md](docs/mcp.md)。

---

## 多架构镜像与版本

项目通过 GitHub Actions（[`.github/workflows/build.yml`](.github/workflows/build.yml)）自动构建 `linux/amd64` 与 `linux/arm64` 双架构镜像并推送至 GHCR（Buildx 构建：前端与 Go 阶段固定在构建机架构上原生执行、Go 用 `GOARCH` 交叉编译，仅运行镜像按目标架构拉取，避免 QEMU 模拟编译；复用 Actions 缓存；推送至 GHCR 无需额外配置，`GITHUB_TOKEN` 自动授权）：

| 触发 | 产出标签 | 用途 |
|------|----------|------|
| push `v1.2.3` 标签 | `1.2.3`、`1.2`、`1`、`latest` | 稳定版 / 锁定大版本 / 回滚 |
| push 到 `main` | `edge`、`sha-xxxx` | 开发版尝鲜 |
| Pull Request | 不推送，仅构建校验 | — |

流水线分三个 job：质量门禁（`gofmt` / `go vet` / `go test -race`）与镜像构建**并行**执行，构建先把双架构镜像以未打标签的 digest 推入 GHCR，由第三个 job 在门禁与构建双双通过后才创建上表标签——既不串行等待，门禁失败也不会产出可用的 `latest` / `edge`（仅残留一个无标签 digest，不占用任何标签）。`main` 分支与 PR 的前端编译由镜像构建统一承担，不在门禁里重复一遍。

版本号按 [RULES.md](RULES.md) 的语义化版本规则由提交内容自动推导（feat → 次版本，fix → 修订号，破坏性变更 → 主版本）。推荐生产环境锁定大版本，自动获取补丁：

```yaml
image: ghcr.io/jingyuan9527/vigil:1
```

---

## 许可证

本项目采用 **AGPL-3.0 双许可**，详见 [LICENSE](LICENSE)：

- **开源使用（默认）**：依据 [GNU AGPL-3.0](https://www.gnu.org/licenses/agpl-3.0.html) 自由使用、修改与分发；通过网络对外提供本程序或其衍生版本的服务时，需按同一许可证公开对应源代码。
- **商业授权（可选）**：需要闭源集成、OEM 或不满足 AGPL 义务的商业部署，请联系作者（[GitHub Issues](https://github.com/jingyuan9527/vigil/issues)）获取商业许可。

---

## 目录结构

```
.
├── Dockerfile              # 多阶段构建（node 前端 + golang 后端）
├── docker-compose.yml      # 源码构建一键部署
├── docker-compose.ghcr.yml # GHCR 预构建镜像部署
├── backend/                # Go 后端
│   ├── cmd/server/main.go  # 入口：配置、扫描调度、HTTP 服务
│   └── internal/
│       ├── config/         # 环境变量与运行时设置
│       ├── docker/         # Docker Engine API 客户端
│       ├── registry/       # 注册表客户端（manifest 摘要 + 鉴权）
│       ├── store/          # SQLite 存储与 CRUD
│       ├── scanner/        # 扫描编排（采集→检测→通知）
│       ├── updater/        # 容器更新编排（拉取→重建→健康检查→回滚）
│       ├── cycle/          # 扫描周期编排（先容器更新，后镜像扫描）
│       ├── notification/   # 多渠道推送
│       ├── mcp/            # 本地 MCP stdio 服务器（AI 助手接入，只读 + 标记）
│       ├── auth/           # 认证与限流
│       └── api/            # REST 路由 + 静态资源服务
└── frontend/               # React + Tailwind 前端
    └── src/pages/          # Dashboard / Images / Containers / Compare / Notifications / Settings
```

