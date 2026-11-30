# kaze-sync v0.8.0 发布说明

[English](RELEASE-NOTES.md) | [简体中文](RELEASE-NOTES.zh-CN.md)

## 这是什么版本

`v0.8.0` (发布于 2026-11-30) 让管理状态工具可以处理冻结改动, 追加排除规则并执行原来只能在网页做的操作; 冻结改动对话框绑定它所显示内容的快照, 折叠的行不再能掩盖之后的改动; 并修复客户端的丢弃以及未发出改动的 `since`. 完整功能介绍请参阅[用户手册](docs/manuals/user-manual.zh-CN.md), [更新日志](CHANGELOG.zh-CN.md), 或 Git tag `v0.1.0` 里的 `v0.1.0` 发布说明. 预编译包与安装包 (`kaze-sync-0.8.0-linux-amd64.tar.gz`, `kaze-sync-0.8.0-windows-amd64.zip`, `kaze-sync-server-0.8.0-linux-amd64.sh`, `kaze-sync-client-0.8.0-linux-amd64.sh`, `kaze-sync-client-0.8.0-windows-amd64-setup.exe`, `SHA256SUMS`, 仅限 x86-64) 在 [GitHub Releases](https://github.com/pellorao/kaze-sync/releases) 页面, 用 `sha256sum -c SHA256SUMS` 校验 ([用户手册 2.1 节](docs/manuals/user-manual.zh-CN.md#21-下载并校验服务端发布包)). 用 `kaze-syncd --version` 和 `kaze-syncc --version` 以及 Git tag `v0.8.0` 识别构建. Windows 安装程序没有代码签名, SmartScreen 会显示警告, 见用户手册.

## 主要更新

- 新增: `tools/adminstatus` 有 `-resolve` (处理冻结改动, 默认只预演, `-yes -approve ID` 才提交), `-rules` (追加排除规则, 只有 `-apply` 才保存) 和针对原来只能在网页做的操作的动词 (默认只预演, `-yes` 才提交).
- 修复: 冻结改动对话框里整范围或折叠目录的决定绑定到它所显示的冻结改动的摘要 (需要新服务端); 丢弃不会删掉服务端探测期间保存的文件; 后续改动的 `since` 不再跑到未发出的文件之前; 较旧的页面刷新不再覆盖较新的. 涉及客户端, 服务端与管理页, 详见[更新日志](CHANGELOG.zh-CN.md).

## 升级

协议 (只有冻结改动对话框的网页表单多一个字段, 旧服务端和旧客户端照样可用), 最低客户端版本和数据库结构都不变. 对话框的快照绑定只在新服务端上生效, 对折叠范围用 `adminstatus -resolve -yes` 也需要新服务端. 先升级服务端 (用 root 运行新的服务端安装包, 或用新二进制运行 `./kaze-syncd install`, [用户手册 15 节](docs/manuals/user-manual.zh-CN.md#15-升级)), 再升级客户端.

## 已知限制

已知限制与 [v0.4.0](CHANGELOG.zh-CN.md) 相同: 服务端安装需要 root, 预编译包仅限 x86-64 且无自动更新 (升级只在你启动时进行), 功能边界见[手册第 18 节](docs/manuals/user-manual.zh-CN.md#18-kaze-sync-不做什么), 不是备份, Windows 符号链接需要开发人员模式, 高频改写的文件会产生大量旧版本, 数据库迁移后的服务端回滚需要升级前的备份.
