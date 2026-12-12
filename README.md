# Bililive-Go for fnOS

把 [bililive-go](https://github.com/bililive-go/bililive-go) 打包成飞牛 fnOS 应用：一个容器里同时跑 bililive-go、nginx 和轻量管理面板，桌面用统一网关、局域网/远程用独立端口，录制文件走 fnOS 官方目录授权。

## 功能

- 多平台直播录制（B 站、抖音、斗鱼、虎牙、快手、YY、AcFun、微博、SOOP 等，取决于上游）
- 桌面入口走 fnOS 统一网关（管理员免密、带登录态）；独立端口入口带 Basic Auth，可配置局域网免密白名单
- 面板：运行状态图形化、直播监控、录像文件、日志、存储、按域名限速
- 录制目录使用「应用设置 → 可访问文件」授权的目录，通过符号链接挂载，升级应用不丢配置、不换目录
- bililive-go 自更新：新版本下载到应用数据目录并持久化，容器重启、应用升级后继续使用

## 安装

在飞牛 fnOS「应用中心 → 手动安装」里选择 `.fpk`。安装包有两个版本，功能完全一样：

| 文件 | 说明 |
| --- | --- |
| `bililivegofnos-<版本>.fpk` | 正常安装版，安装/升级时从 GHCR 拉取镜像 `ghcr.io/xiaoyuowo/bililivego-fnos:<版本>` |
| `bililivegofnos-<版本>-offline.fpk` | 离线安装版，镜像已经打进安装包，安装时自动 `docker load`，适合访问不了 ghcr.io 的设备 |

安装向导里需要填：Web 端口（默认 18080）、直连用户名与密码（至少 8 位）、上行限速、录制目录（可留空）。

安装完成后：

- 桌面图标「Bililive-Go」打开统一网关面板
- 面板里的「打开完整界面」会自己判断当前是内网还是 fnConnect 远程访问，打开对应的 bililive-go 界面
- 局域网直连：`http://<NAS IP>:<端口>/`，用向导里的用户名密码登录

## 直连端口与免密

独立端口入口用 Basic Auth 保护，面板「网络与安全」里可以设置免密范围（局域网 / 全部 / 自定义 IP 或网段）。

- **局域网客户端**：源 IP 是客户端自己的地址，命中免密范围就直接放行；
- **NAS 本机与 fnConnect 远程访问**：这两类请求进入容器时源地址都会变成 Docker 网关地址（例如 `172.21.0.1`），
  paneld 会把网关地址放在白名单最前面用 `deny` 排除，所以它们**始终需要用户名密码**。
  这是有意的安全设计：否则面板里选「全部免密」时，fnConnect 远程入口也会被一并放开。

> 因此从 NAS 本机 `curl 127.0.0.1:<端口>/` 不带密码返回 401 是正常的，不是免密失效。

面板的「局域网」预设是 `127.0.0.1/32` 加 `192.168.0.0/16`：前者是容器内回环，不包含 NAS 本机；
后者只覆盖 `192.168.x.x` 网段。如果你的局域网是 `10.x` 或 `172.x` 这类网段，请选「自定义」填实际网段
（例如 `172.23.0.0/16`），否则「局域网免密」不会覆盖你的设备。

直连密码在容器的 `/tmp/htpasswd` 里以 **bcrypt（`$2y$`，cost 10）** 哈希存储，文件在 tmpfs、权限 0600、不落盘；
容器启动时用向导里的密码即时生成。

注意：直连端口是 HTTP，Basic Auth 的凭据在链路上是 base64（等同明文），同一局域网内可被抓包看到；
远程访问请走 fnConnect（HTTPS）。

## 升级

在应用中心直接升级应用包即可。配置在 `@appconf`、数据与录制目录在 `@appdata` 和授权目录，升级不会动它们。

> 离线安装版升级时，新镜像会在升级回调里 `docker load`；如果应用中心先启动容器导致起不来，点一次应用中心的「重启」即可。

## 卸载

卸载时应用中心会询问「应用数据如何处理」：

- **保留数据（默认）**：`@appconf`、`@appdata`（配置、日志、下载的工具、自更新版本）全部保留，重新安装后沿用；
- **清除应用数据**：只清空这些目录里的内容，目录本身保留（与商店应用一致），`@appconf` 里的 `installer-variables` 也会保留。

两种情况都**不会删除录制文件**：录像在「可访问文件」授权的目录里，卸载流程不碰它；
如果录制目录用的是应用共享目录（没有授权目录时的回退位置），该共享目录里的内容会被「清除应用数据」清空。

## 关于 bililive-go 自更新

应用包里的 bililive-go 固定在上游某个提交。上游发布新版本后，可以直接在 bililive-go 完整界面的「设置 → 更新」里检查、下载并应用，不需要等 fnOS 应用包更新：

- 新版本二进制下载到 `/vol1/@appdata/bililivegofnos/tools/`，`launcher-state.json` 也在 `@appdata` 下，都是持久化目录
- 应用更新时容器进程原地切换到新版本，容器不重启、nginx 与面板不受影响；有正在录制时会提示「等待录制结束」或「立即升级」
- 之后容器重启、应用升级，都会继续启动自更新后的版本
- 如果应用包内自带的版本比自更新版本更新（例如我们修了 fnOS 适配并升级了应用包），启动时会自动回到包内版本；也可以在完整界面的更新页选择「优先使用应用自带版本」

默认 `config.yml` 已开启自动检查（24 小时）与自动下载，应用更新动作仍需在界面里确认，避免打断录制。

版本源由容器里的面板后端提供（`VERSION_API_URL` → `paneld /api/versions`），数据来自 GitHub Releases：
上游官方的版本 API 更新到 v0.7.39 后长期没有跟进，如果直接用它，bgo 会一直认为「已是最新」。
GitHub 拿不到时自动回退到上游官方 API，并缓存 10 分钟避免频繁请求。

## 数据位置

| 路径 | 内容 |
| --- | --- |
| `/vol1/@appconf/bililivegofnos/` | 配置（`config.yml`）、录制目录符号链接 |
| `/vol1/@appdata/bililivegofnos/` | 日志、数据库、工具、自更新版本、`launcher-state.json` |
| 授权目录 | 录制文件（安装时在「可访问文件」里授权） |
| `/vol1/@appshare/bililive-go/` | 应用共享目录（没有授权目录时的回退位置） |

卸载不会删除 `@appconf` 与 `@appdata`；确认不再需要时可手动删除。

## 从源码构建

需要 Docker、`fnpack`（1.3.3+，签名需要 1.3.3+）和 Linux 环境：

```bash
./scripts/build.sh                          # 正常安装版（无证书时为调试包）
FNPACK_KEY=developer.key FNPACK_CERT=developer.crt ./scripts/build.sh
VARIANT=offline ./scripts/build.sh          # 离线安装版（把镜像打进包，体积约 300 MB+）
```

版本号只在 `manifest` 里改一处即可，镜像标签、面板版本、fpk 文件名都由 `scripts/env.sh` 统一取值。

推送 `release` 分支或打 `v*` 标签时，GitHub Actions（`.github/workflows/release.yml`）会：

1. 构建镜像并推送到 `ghcr.io/xiaoyuowo/bililivego-fnos`（`<版本>` 与 `latest`）
2. 用仓库 Secrets 里的 `XIAOYU_DEV_CRT` / `XIAOYU_DEV_KEY` 签名，产出正常安装版与离线安装版两个 `.fpk`
3. 创建/更新对应的 GitHub Release 并附上两个安装包

## 许可

本项目是 bililive-go 的 fnOS 打包与适配层，遵循仓库内 LICENSE；bililive-go 本身遵循其上游许可。
