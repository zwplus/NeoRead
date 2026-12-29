# NeoRead Plus 的 Windows 更新

这是 zwplus 分支的独立 Windows x64 安装包。它使用自己的应用 ID、安装位置、书库和更新渠道，可以保留已经安装的 NeoRead。安装器会拒绝把 Plus 安装到含有 `NeoRead.exe` 的原版目录。Plus 不会在 Windows 上抢占原有的 `neoread://` 关联。两个版本使用相同的浏览器扩展和引用插件端口，同时启动时只有先占用端口的一方能接收请求。

## 首次安装

运行 `NeoReadPlus-0.15.0-win-x64.exe`，保留默认安装目录。首次使用默认书库位于 `%APPDATA%\NeoRead Plus\library`。不要让两个版本直接共用同一书库。要试用现有数据，请先完全退出原程序并备份整个书库，只用副本做兼容性验证。也可以先导入一份普通 PDF 试读。

坚果云同步默认关闭。详见[WebDAV 设置](webdav.md)。

## 检查更新

从「关于 NeoRead Plus → 检查更新」手动查询。安装版在运行时也会按日检查，有新版时由用户确认下载。客户端读取 [zwplus/NeoRead 最新正式版](https://api.github.com/repos/zwplus/NeoRead/releases/latest)，从[本项目发布页](https://github.com/zwplus/NeoRead/releases)下载与版本和平台相符的安装包，并核对同一版本下的 `SHA256SUMS.txt`。未发布正式版时不提示升级。检查失败时可手动打开本项目发布页。

不需要另外租服务器。仓库及发布附件需要公开可读，用户网络需要能访问 GitHub API 和附件下载地址。客户端不使用 GitHub 密钥。校验值用于核对文件完整性，不能代替代码签名。

## 以后给 Plus 制作更新

1. 在准备发布的分支把根目录与 `apps/desktop/package.json` 的版本号一同递增，并补全 `docs/release-notes.json`。例如下一版可用 `0.15.1`。
2. 在 Windows x64 上使用项目锁定的依赖，执行 `node scripts/release-source.mjs`，完成测试后执行 `pnpm.cmd package`。打包脚本会在隔离目录验证运行时，生成安装包和校验清单，不会自动上传。
3. 确认允许公开发布后，在 `zwplus/NeoRead` 对应的 Plus 提交上创建正式 Release。标签必须为 `v主版本.次版本.修订号`，例如 `v0.15.1`。将 `release/NeoReadPlus-0.15.1-win-x64.exe` 与 `release/SHA256SUMS.txt` 一同作为附件，设为最新正式版。仅推代码、创建标签或留在草稿/预发布状态不会提供正式更新。
4. 用之前安装的 Plus 和空白测试书库检查更新，核对版本、校验结果、重启及书库保留情况。不要上传书库、配置、凭据或整个工作目录。

本说明针对 Plus 的本地打包和自有渠道。仓库内关于原项目 Pro 镜像的说明不适用于这个 Windows 包。
