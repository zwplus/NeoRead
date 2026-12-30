# NeoRead Plus 的 Windows 更新

这是 zwplus 分支的独立 Windows x64 安装包。它使用自己的应用 ID、安装位置、书库和更新渠道，可以保留已经安装的 NeoRead。安装器会拒绝把 Plus 安装到含有 `NeoRead.exe` 的原版目录。Plus 不会在 Windows 上抢占原有的 `neoread://` 关联。两个版本使用相同的浏览器扩展和引用插件端口，同时启动时只有先占用端口的一方能接收请求。

## 首次安装

从 [Plus 最新正式版](https://github.com/zwplus/NeoRead/releases/latest)下载 Windows x64 安装包和同一版本的 `SHA256SUMS.txt`。0.15.4 安装包未签名。在下载目录打开 PowerShell，按实际文件名运行以下命令，核对输出与清单中同名文件的 SHA-256 是否一致。若不一致，请勿运行安装包。

```powershell
Get-FileHash -Algorithm SHA256 -LiteralPath .\NeoReadPlus-0.15.4-win-x64.exe
```

核对无误后运行安装包，首次安装保留默认目录。默认书库位于 `%APPDATA%\NeoRead Plus\library`。不要让两个版本直接共用同一书库。要试用现有数据，请先完全退出原程序并备份整个书库，只用副本做兼容性验证。也可以先导入一份普通 PDF 试读。

坚果云同步默认关闭。详见[WebDAV 设置](webdav.md)。

## 检查更新

从「关于 NeoRead Plus → 检查更新」手动查询。安装版在运行时也会按日检查，有新版时由用户确认下载。客户端读取 [zwplus/NeoRead 最新正式版](https://api.github.com/repos/zwplus/NeoRead/releases/latest)，从[本项目发布页](https://github.com/zwplus/NeoRead/releases)下载与版本和平台相符的安装包，并核对同一版本下的 `SHA256SUMS.txt`。未发布正式版时不提示升级。检查失败时可手动打开本项目发布页。

**旧版更新失败时**，请按上文步骤手动下载并校验新版。保存编辑、完全退出 Plus、备份整个 Plus 书库后，运行新安装包并沿用原 Plus 安装目录。

**下载续传从运行 0.15.4 后生效。** 同一次安装包下载中，已写入部分数据且已知总大小时，若连续 2 分钟无进展、读取中断或提前结束，客户端最多尝试续传一次。服务器必须返回与剩余字节范围匹配的内容。退出后不会保留续传进度，写盘错误和校验失败不会触发续传。

不需要另外租服务器。仓库及发布附件需要公开可读，用户网络需要能访问 GitHub API 和附件下载地址。客户端不使用 GitHub 密钥。校验值用于核对文件完整性，不能代替代码签名。

## 以后给 Plus 制作更新

1. 在准备发布的分支把根目录与 `apps/desktop/package.json` 的版本号一同递增，并补全 `docs/release-notes.json`。下文以 `0.15.4` 为例。
2. 在 Windows x64 上使用项目锁定的依赖，执行 `node scripts/release-source.mjs`，完成测试后执行 `pnpm.cmd package`。打包脚本会在隔离目录验证运行时，生成安装包和校验清单，不会自动上传。
3. 确认允许公开发布后，在 `zwplus/NeoRead` 对应的 Plus 提交上创建正式 Release。标签必须为 `v主版本.次版本.修订号`，例如 `v0.15.4`。将 `release/NeoReadPlus-0.15.4-win-x64.exe` 与 `release/SHA256SUMS.txt` 一同作为附件，设为最新正式版。仅推代码、创建标签或留在草稿/预发布状态不会提供正式更新。
4. 用之前安装的 Plus 和空白测试书库检查更新，核对版本、校验结果、重启及书库保留情况。不要上传书库、配置、凭据或整个工作目录。

本说明针对 Plus 的本地打包和自有渠道。仓库内关于原项目 Pro 镜像的说明不适用于这个 Windows 包。

## Agent 离线查找

Windows x64 目录包和安装包在 `resources/bin` 中附带 [fd 10.3.0](https://github.com/sharkdp/fd/releases/tag/v10.3.0) 和 [ripgrep 15.1.0](https://github.com/BurntSushi/ripgrep/releases/tag/15.1.0)。两者选用 MIT 许可，原始版权及许可全文见同目录的 `fd-LICENSE.txt`、`rg-LICENSE.txt`。工具本身可离线查文件名和正文。远程模型仍需要网络。

工作区使用默认权限时，`find` 和 `grep` 仍须通过审批。完全访问模式沿用原有审批策略。只读和工作区写入模式的 `find` 继续通过 Go 限制文件访问，不开放原生 `grep`。阅读对话的工具清单保持不变。

Pi SDK 1.11.0 的 `ensureTool` 原先依次查找 Agent 缓存和 PATH，找不到时可能联网下载。项目通过 pnpm 补丁修改 `getToolPath`，仅在 Windows x64 的 `agent.asar` 内根据模块位置解析这两个程序的绝对路径，按归档内的 `search-tools.json` 校验 SHA-256。缺件或校验失败时工具调用报错，请重新构建或修复安装。不会回退到缓存、PATH 或下载，也不修改系统 PATH。升级 Pi 时须重新检查补丁和权限测试。

### 构建和验证

`pnpm.cmd package:dir` 和 `pnpm.cmd package` 在 Windows x64 上按 [构建脚本](../scripts/windows-search-tools.mjs) 的固定版本从官方 GitHub Releases 下载 ZIP。默认缓存位于 `apps/desktop/bin/search-cache/`，每次打包校验 ZIP、EXE 和 MIT 许可原文。使用系统自带的 `System32/tar.exe` 解包。缓存损坏时会停止构建。

要避免打包时下载这两个工具，请将 `NEOREAD_BUILD_SEARCH_TOOLS` 设为包含以下两个原始 ZIP 的目录绝对路径。显式指定目录后，缺件即报错。其他构建依赖仍需单独准备。

| 文件 | SHA-256 |
| --- | --- |
| `fd-v10.3.0-x86_64-pc-windows-msvc.zip` | `318aa2a6fa664325933e81fda60d523fff29444129e91ebf0726b5b3bcd8b059` |
| `ripgrep-15.1.0-x86_64-pc-windows-msvc.zip` | `124510b94b6baa3380d051fdf4650eaa80a302c876d611e9dba0b2e18d87493a` |

打包后可运行 `node scripts/package-smoke.mjs` 重验。脚本将目录包复制到带中文和空格的临时路径，使用随包 Electron 加载真实 Agent，模拟模型响应并禁用测试进程的网络连接。默认权限用空 PATH 和空缓存，完全访问模式放入无效的同名工具，均核对实际启动路径和中文结果。受限模式用模拟宿主目录验证没有调用本地工具。
