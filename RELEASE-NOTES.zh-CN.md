# kaze-sync v0.8.1 发布说明

[English](RELEASE-NOTES.md) | [简体中文](RELEASE-NOTES.zh-CN.md)

## 这是什么版本

`v0.8.1` (发布于 2026-12-01) 修复服务端的冻结改动对话框 (单行决定, 整范围批准) 和管理页刷新重试, 并给管理状态工具新增 `push-del`, `push-test`, `versions` 和 `ls`. 完整功能介绍请参阅[用户手册](docs/manuals/user-manual.zh-CN.md), [更新日志](CHANGELOG.zh-CN.md), 或 Git tag `v0.1.0` 里的 `v0.1.0` 发布说明. 预编译包与安装包 (`kaze-sync-0.8.1-linux-amd64.tar.gz`, `kaze-sync-0.8.1-windows-amd64.zip`, `kaze-sync-server-0.8.1-linux-amd64.sh`, `kaze-sync-client-0.8.1-linux-amd64.sh`, `kaze-sync-client-0.8.1-windows-amd64-setup.exe`, `SHA256SUMS`, 仅限 x86-64) 在 [GitHub Releases](https://github.com/pellorao/kaze-sync/releases) 页面, 用 `sha256sum -c SHA256SUMS` 校验 ([用户手册 2.1 节](docs/manuals/user-manual.zh-CN.md#21-用安装包安装服务端)). 用 `kaze-syncd --version` 和 `kaze-syncc --version` 以及 Git tag `v0.8.1` 识别构建. Windows 安装程序没有代码签名, SmartScreen 会显示警告, 见用户手册.

## 主要更新

- 修复: 冻结改动对话框里只针对单行的决定不再因整范围摘要被拒绝, 整范围批准绑定它所显示的内容 (需要新服务端); 管理页最新数据刷新失败时最多重试三次. 详见[更新日志](CHANGELOG.zh-CN.md).
- 新增: `tools/adminstatus` 的动词 `push-del`, `push-test`, `versions` 和 `ls`.

## 升级

协议, 最低客户端版本和数据库结构都不变, 客户端代码自 v0.8.0 起也没有改动. 修复在新服务端上生效, 先升级服务端 (用 root 运行新的服务端安装包, 或用新二进制运行 `./kaze-syncd install --data <同一目录>` (OpenWrt 上之前用过 `--wan` 的要再带上), [用户手册 15 节](docs/manuals/user-manual.zh-CN.md#15-升级)); 客户端可升可不升.

## 已知限制

已知限制与 [v0.4.0](CHANGELOG.zh-CN.md) 相同: 服务端安装需要 root, 预编译包仅限 x86-64 且无自动更新 (升级只在你启动时进行), 功能边界见[手册第 18 节](docs/manuals/user-manual.zh-CN.md#18-kaze-sync-不做什么), 不是备份, Windows 符号链接需要开发人员模式, 高频改写的文件会产生大量旧版本, 数据库迁移后的服务端回滚需要升级前的备份.
