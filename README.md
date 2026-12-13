<p align="center">
  <img src="ICON_256.PNG" width="120" alt="Bililive-Go for fnOS">
</p>

<h1 align="center">Bililive-Go for fnOS</h1>

<p align="center">
  <strong>为飞牛 fnOS 打造的多平台直播录制应用</strong><br>
  集成 bililive-go、中文管理面板、录像管理与网络安全设置
</p>

<p align="center">
  <a href="https://github.com/xiaoyuowo/fnos-bililive-go/releases/latest"><img src="https://img.shields.io/github/v/release/xiaoyuowo/fnos-bililive-go?style=flat-square" alt="Release"></a>
  <a href="https://github.com/xiaoyuowo/fnos-bililive-go"><img src="https://img.shields.io/badge/fnOS-%E2%89%A5%201.2.1200-blue?style=flat-square" alt="fnOS"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-GPL--3.0-green?style=flat-square" alt="License"></a>
</p>

<p align="center">
  <strong><a href="https://github.com/xiaoyuowo/fnos-bililive-go/releases/latest">下载最新版</a></strong> ·
  <strong><a href="#安装">安装指南</a></strong> ·
  <strong><a href="#快速上手">快速上手</a></strong> ·
  <strong><a href="https://github.com/xiaoyuowo/fnos-bililive-go/issues">问题反馈</a></strong>
</p>

---

将 [bililive-go](https://github.com/bililive-go/bililive-go) 封装为可直接安装的 fnOS 应用，无需手动维护 Docker 容器。打开桌面图标即可添加直播间、查看录制状态和管理录像，也可以进入 bililive-go 完整 Web 界面使用全部功能。

> 本项目是第三方 fnOS 打包与适配，并非 bililive-go 或飞牛官方产品。支持的直播平台与录制能力取决于 bililive-go 上游及各平台接口。

## 功能特性

- **多平台直播录制**：支持哔哩哔哩、抖音、斗鱼、虎牙、快手、YY、AcFun、微博、SOOP 等平台，可自动监听开播状态。
- **fnOS 中文管理面板**：集中查看直播间、实时网速、录制文件、磁盘空间、日志和存储统计。
- **完整 bililive-go 界面**：提供直播间、Cookie、弹幕、文件、任务队列、调度器与录制设置等上游功能。
- **内网与远程访问**：局域网通过独立端口访问，远程可通过 fnConnect 进入，无需手动寻找对应入口。
- **网络与访问控制**：支持按域名或 IP/CIDR 限制上行流量，并提供 Basic Auth 和可配置的 IP 免密范围。
- **数据持久化**：配置、日志、录像和自更新版本在重启或升级后保留；bililive-go 可在界面内独立更新。

## 界面预览

### fnOS 管理面板

![fnOS 管理面板](screenshots/01-overview.png)

| bililive-go 完整界面 | fnOS 应用设置 |
| --- | --- |
| ![bililive-go 监控列表](screenshots/04-bgo-monitor.png) | ![fnOS 应用运行设置](screenshots/05-fnos-settings.png) |

## 安装

### 环境要求

- x86_64 架构的飞牛 fnOS
- fnOS **1.2.1200 或更高版本**
- 足够的录像存储空间

### 下载安装包

前往 [Releases](https://github.com/xiaoyuowo/fnos-bililive-go/releases/latest) 下载 `.fpk`，两种安装包功能相同：

| 安装包 | 适用场景 |
| --- | --- |
| `bililivegofnos-<版本>.fpk` | 正常安装版，安装或升级时从 GHCR 拉取镜像，体积较小。 |
| `bililivegofnos-<版本>-offline.fpk` | 离线安装版：包内自带镜像根文件系统，安装时由应用中心本地构建镜像，适合无法访问 GHCR 或需要离线部署的设备。 |

### 安装到 fnOS

1. 打开 **应用中心 → 手动安装**，选择下载的 `.fpk`。
2. 按向导设置 Web 端口、直连用户名和密码；密码至少 8 位，Web 端口默认为 `18080`。
3. 上行限速和录制目录可先保持默认，安装后均可修改。
4. 安装完成后，点击桌面的 **Bililive-Go** 图标打开管理面板。

## 快速上手

1. **添加直播间**：进入「直播间」，粘贴直播间地址，例如 `https://live.bilibili.com/123`，选择是否立即监听并添加。
2. **查看状态与录像**：在「概览」查看监听、录制和网速，在「存储」查看录像文件及空间占用。
3. **使用完整功能**：点击「概览 → 打开完整界面」，进入 bililive-go 设置、文件、弹幕、任务队列和更新页面。

### 访问方式

| 场景 | 入口 |
| --- | --- |
| fnOS 桌面 | 点击 **Bililive-Go** 图标，使用 fnOS 管理员登录态。 |
| 局域网直连 | `http://<NAS IP>:<Web 端口>/`，使用安装时设置的账号和密码。 |
| fnConnect 远程 | 先打开桌面管理面板，再点击「打开完整界面」，自动选择远程入口。 |

### 设置录制目录

在 **应用设置 → 可访问文件** 中授权录像目录：

- 录制目录留空时，使用第一个可写的授权目录；没有授权目录时使用应用共享目录。
- 指定目录时，必须先授权该目录或其上级目录，再到 **应用设置 → 运行设置** 保存并重启。
- 更换目录不会自动迁移旧录像，需要手动复制。

## 升级与数据

- **升级应用**：在应用中心直接安装新版 `.fpk`，配置、应用数据和授权目录中的录像均会保留。
- **更新 bililive-go**：在完整界面的「设置 → 更新」中检查并应用上游版本，无需等待 fnOS 应用包更新。
- **卸载应用**：建议选择「保留数据」。授权目录中的录像不会被卸载流程删除；选择「清除应用数据」前，请备份配置和应用共享目录中的录像。

<details>
<summary>查看数据目录</summary>

| 位置 | 内容 |
| --- | --- |
| `/vol1/@appconf/bililivegofnos/` | bililive-go 配置、面板设置、录制目录链接 |
| `/vol1/@appdata/bililivegofnos/` | 日志、数据库、下载的工具、自更新版本 |
| fnOS 授权目录 | 录制文件 |
| `/vol1/@appshare/bililive-go/` | 没有授权目录时使用的应用共享目录 |

</details>

## 安全提示

- 独立端口的免密范围默认关闭。域名访问始终要求账号和密码；IP 或 localhost 访问可按照「网络与安全」中的规则免密。
- 不要随意开启「全部 IP 免密」。使用 `10.x`、`172.x` 等局域网时，请选择「自定义」并填写实际网段。
- 独立端口使用 HTTP，远程访问请使用 fnConnect HTTPS，避免账号密码在不安全链路中传输。

## 从源码构建

需要 Linux、Docker 和 `fnpack` 1.3.3 或更高版本：

```bash
# 正常安装版
./scripts/build.sh

# 离线安装版，包内自带镜像根文件系统，安装时本地构建
VARIANT=offline ./scripts/build.sh

# 使用开发者证书签名
FNPACK_KEY=developer.key FNPACK_CERT=developer.crt ./scripts/build.sh
```

版本号统一维护在 `manifest`。推送 `release` 分支、推送 `v*` 标签或手动运行 Release 工作流时，GitHub Actions 会构建镜像、生成两种安装包并发布到 GitHub Releases。

## 许可与致谢

本项目采用 [GPL-3.0](LICENSE) 许可。感谢 [bililive-go](https://github.com/bililive-go/bililive-go) 及其上游贡献者；bililive-go 本身遵循其上游许可。
