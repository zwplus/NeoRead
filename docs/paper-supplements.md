# 一篇论文下阅读多份 PDF

适用于 NeoRead Plus 0.15.5 及以上版本。已有库首次打开会新增关联表，原有文献保持独立。升级前请备份书库。

1. **两份 PDF 都在论文库**　按住 Ctrl 逐项选择正文和附录，点批量工具栏或右键菜单里的「关联为附录」，选中主论文并确认。一次可加 31 份。已有附录的论文只能选作主论文。
2. **从正文添加**　单击主论文打开详情，点「管理 PDF 附录」，搜索并勾选已有 PDF，或点「添加新 PDF」导入一份文件。若导入成功后关联失败，文件仍在库里，可从已有文献中选择。文件已在回收站或图书库时，请先恢复或移回论文库。
3. **阅读与查找**　表格里点标题旁的「附录」展开，双击正文或附录，或选中后按 Enter。卡片视图展开后点击附录标题。搜索命中附录时显示所属论文并展开，每组计一篇。各 PDF 仍有独立的阅读位置、解析、译文、批注、笔记与对话。原有「添加附件」继续提供文件预览、下载和项目链接。
4. **联合提问**　在正文或附录阅读器里查看输入区上方的检索范围。默认检索同组 PDF，点击可切换为仅当前 PDF。使用支持工具调用的模型，可要求“对照正文和附录中的实验设置，分别引用原文”。点击回答里的资料引用回到对应 PDF。关联不会自动把整组文件作为聊天附件发送。模型可按需获取命中片段，未解析的页面可能查不到。超过 32 份 PDF 的组仅检索当前 PDF。
5. **单独解除**　在「管理 PDF 附录」、附录详情或附录行右键菜单点「解除关联」。原 PDF 立即恢复独立显示。移入回收站或移至图书库会暂停显示关联，移回后恢复。永久删除某份 PDF 会清除涉及它的关系，其余文件保留。

启用 [WebDAV](webdav.md) 时，两台设备都需使用支持分组的版本。修改后先在本机同步，再在另一台同步。聊天记录只保留在本机，译文与解析结果按各设备的同步选项处理。

## Quick guide

In Papers, Ctrl-click the PDFs, choose **Link as supplements**, select the main paper and confirm. To add an existing or new PDF later, use **Manage PDF supplements** in paper details. Expand **Supp.** and double-click a row to open its full reader. Click the search scope above chat to restrict retrieval to the current PDF. Joint retrieval supports up to 32 PDFs and requires a tool-capable model. Use **Unlink** to restore an independent entry without reimporting. Both devices need a compatible build for WebDAV to display groups.
