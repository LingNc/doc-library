# 共享经验笔记

经验笔记是写入已授权文档根的本地 Markdown，不是个人私有空间或远程协作服务。普通 source 默认只读；只有显式配置 `notes_dir` 的 source 才允许笔记操作。配置示例在 [experience-notes.yaml](../examples/config/experience-notes.yaml)，完整字段约束和错误语义见[调用契约](contract.md#笔记写入接口)。

## 启用

为需要共享经验笔记的 source 设置一个源根内相对目录，并确保生成的 `.md` 路径通过该 source 的 include/exclude/extensions。示例把 `knowledge/example` 纳入include，同时将其声明为笔记目录。使用前请把示例中的 `root` 改成你明确授权的文档根，并检查该目录的访问控制；有目录访问权限的人都可以读取、覆盖或删除其中任意人的笔记。

笔记目录在首次写操作时按需创建，配置加载不会创建目录。不要将它放在缓存目录中，也不要把普通正式资料放入此目录。`notes_dir` 省略或为空时该source仍只读，CLI不会为只读source放宽权限。

## CLI工作流

先创建笔记。`--content`作为正文传入；较长文本可用`--content-file`，避免shell引号和换行转换：

```bash
doc-library note --config path/to/experience-notes.yaml \
  --action create --source project --title "部署经验" \
  --content "初次使用后记录的经验总结。"
```

创建响应中的 `notes[0].doc` 和 `notes[0].revision` 分别赋给后续命令使用的 `DOC`、`REV`（例如由调用脚本从JSON解析；不要手工编造路径或revision）。查询笔记清单或读取指定笔记：

```bash
doc-library note --config path/to/experience-notes.yaml \
  --action list --source project --limit 100

doc-library note --config path/to/experience-notes.yaml \
  --action read --source project --doc "$DOC"
```

更新时提交 `read` 返回的revision，且content必须是完整Markdown文档（包括 `# 标题`）。如果返回revision冲突，先重新读取；比较新旧内容并协调保留哪些修改，再以最新revision更新，不要自动重试旧内容。删除也是带revision的软删除；需要恢复时先read已删除路径，使用其最新revision调用restore。

```bash
doc-library note --config path/to/experience-notes.yaml \
  --action update --source project --doc "$DOC" --revision "$REV" \
  --content-file /path/to/full-note.md

doc-library note --config path/to/experience-notes.yaml \
  --action delete --source project --doc "$DOC" --revision "$REV"
```

单次JSON请求可用`--stdin`或`--request FILE`，JSONL使用`--jsonl`逐行执行。CLI创建既支持`--content TEXT`，也支持`--content-file FILE`。单次失败退出码为2；JSONL会为错误行输出错误、继续处理后续行，若有任意失败则最终退出码为1。遇到非零退出码时应同时检查每行响应的`ok`及`error`。

## 内容与并发

创建时传入标题和正文，服务端生成规范形式`# 标题`、空行、正文。若正文开头已含相同一级标题及空行，会剥除这一重复部分。相同source下规范化后的Markdown字节完全相同会去重。创建不接受仅有标题而没有正文的笔记。

更新使用完整Markdown；`title`只用于create。正文须为非空UTF-8文本、不含NUL，最大1 MiB，或配置的`limits.max_file_bytes`（取较小值）；标题最多512 UTF-8字节。revision是内容SHA-256，因此相同内容revision相同。更新/删除/恢复必须匹配当前revision，冲突时由调用方重新读取和协调。

列表只返回活动笔记，不含正文；使用`limit`/`offset`分页。删除不立即清除内容：删除正文、墓碑及过往更新归档保存在笔记目录内部的`.history/`，读取已删除路径可取得恢复信息，但没有独立回收站列表，也没有通用历史版本回滚接口。恢复后可再次读取和编辑。需物理清理时，应在协调所有使用者并停用工具后，按本组织的数据保留政策处理整个文档根的备份和归档；不要尝试把软删除当作擦除保证。

保存笔记不提升检索频次；后续搜索/读取会在正常扫描时发现新内容，无需重启实例。并发的单笔记写操作经源级锁序列化并用revision阻止陈旧覆盖，但这不提供跨多笔记事务或查询期间的全库快照。`.history`、`.lock`和`.doc-library-note-tmp-*`是实现保留路径，不应手工更改或纳入外部管理流程。
