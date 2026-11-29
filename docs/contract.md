# 调用契约

本文记录当前公开类型与调用约定，实际验收见 [validation.md](validation.md)。生产Go包名 `doclibrary`，导入路径 `doc-library/pkg/doclibrary`，module `doc-library`；`New(Config)` 创建实例，`Execute(context.Context, Request)` 执行一次请求。CLI与Go包使用同一检索实现。

## 文档来源与配置

配置 `sources` 是 `{id,root,include,exclude,extensions,weight,notes_dir,publications}` 数组。每个id在配置中唯一，以字母或数字开头，只含字母、数字、下划线、连字符和点；命中的 `source` 与根内相对 `doc` 共同标识文件，不同资料中的同名文件不会合并成一个身份。普通检索源只读；可选 `notes_dir` 仅授权在对应源根内对符合来源过滤规则的 Markdown 笔记执行增删改查，不改变其余原始文档只读边界。使用[三资料配置](../examples/config/libraries.yaml)可接入本工作区YanTrace、exam-zh和LuaDraw。工具本身没有这些库的固定路径或专有命令。

CLI中的配置根路径和缓存相对配置文件所在目录解析；直接Go调用的相对路径按调用进程工作目录解析。配置只读授权目录，不复制原始文档。`include/exclude` 使用根内斜杠路径和glob，`**/` 可匹配零层或多层；`extensions` 进一步限制文件类型。直接read、grep和路径导航同样受配置限制，不能靠猜文件名绕过排除规则。路径不允许绝对文件名、`..`或符号链接逃逸。

可选配置：

| 配置 | 默认/含义 |
| --- | --- |
| `cache_dir` | 系统用户缓存目录下doc-library；显式配置可共享或隔离 |
| `cache_mode` | `readwrite`；`off`禁用持久缓存 |
| `search.match` | `any`；可用`all`、`phrase` |
| `search.limit` | 5条 |
| `search.snippet_chars` | 每片段1200字符 |
| `search.max_chars` | 正文总预算6000字符，元数据另计 |
| `limits.max_file_bytes` | 单文件256MiB，超额明确报错 |
| `limits.max_files` / `max_total_bytes` | 0表示未配置总文件数/总源字节配额 |
| `limits.max_results` | 1000条结果上限 |
| `limits.read_lines` | 读源文件最多400行 |
| `frequency.enabled` | 主动读取和高频记录开关 |
| `frequency.max_entries` / `text_chars` | 256条/每条2048字符 |
| `pdf.timeout_seconds` | 每个PDF提取/渲染的超时120秒 |
| `pdf.pdftotext` / `pdftoppm` | 可指定宿主程序位置；按需使用 |
| `output.version` | 1（兼容默认）；可选v2紧凑wire响应 |
| `output.include_bbox` | v1默认true、v2默认false；可选bool覆盖 |

## 笔记写入接口

检索接口不提供写权限。需要明确配置某个 `source.notes_dir` 才能调用独立的笔记接口；空值或省略保持该 source 只读。`notes_dir` 是源根内规范的相对目录，不得是根目录、缓存目录或包含符号链接；生成的 Markdown 文件还必须满足该 source 的 `include/exclude/extensions` 规则。建议为可写 source 使用单独、受控的文档根，并把 `notes_dir` 放在 `include` 内，例如 [经验笔记配置](../examples/config/experience-notes.yaml)。目录可在首次写操作时创建；配置校验不替用户创建目录。

Go API 为 `Library.Note(context.Context, NoteRequest) (NoteResponse, error)`，输入 schema 由 `NoteSchema()` 独立生成，不并入检索 `Request`/`schema`。8个字段为 `action`、`source`、`doc`、`title`、`content`、`revision`、`limit`、`offset`；只有 `action` 必填，取 `create/list/read/update/delete/restore`。source 仅当恰有一个可写 source 时可省略；否则必须指定一个。`doc` 是API返回的源根相对路径。

- `create` 只接受 `title` 和Markdown正文 `content`，创建文件名为随机 `note-<24位小写十六进制>.md`。正文规范化为 `# 标题\\n\\n正文`；若正文已以完全相同的首级标题及空行开头，会去掉重复标题。完全相同的规范化Markdown字节内容在该source内去重，响应 `deduplicated:true`。
- `list` 按 `doc` 排序，支持 `limit`（0或省略为100，最大100）及非负 `offset`，分页时可返回 `next_offset`。列表仅含活动笔记，不返回正文。
- `read` 返回正文及SHA-256 `revision`。`update` 的 `content` 是完整Markdown文本，必须包含标题，不接受 `title`；更新、删除和恢复均需提交刚读取的revision。revision不匹配会冲突失败，调用方应重新读取并让用户/上层逻辑协调后再试。
- `delete` 是可恢复的软删除：正文与墓碑保存在该notes目录的保留 `.history/` 内；读已删除路径可取得删除状态及恢复所需内容/revision。`restore` 需使用删除状态的revision。列表不提供回收站。旧版本归档留在文件系统中，但没有通用历史版本回滚API。

内容必须是非空UTF-8 Markdown且不含NUL；正文上限为1 MiB与 `limits.max_file_bytes` 的较小值，标题最多512 UTF-8字节。笔记不是个人私有：任何能访问该source目录的调用者都能读取、更新或删除其他贡献者的笔记；本地API不提供所有者身份、认证或远端用户隔离。revision用于避免静默覆盖陈旧内容，不是授权机制。笔记保存不增加检索高频计数；新建/更改的笔记会在后续查询扫描时自然出现，无需重启Library。与并发外部编辑或多项跨文件改动不构成全局事务/快照保证。

保留 `.history/`、`.lock`、`.doc-library-note-tmp-*` 等内部路径不得作为普通文档索引、读取或高频结果；不要手工编辑它们。软删除不等于物理擦除，归档历史仍在源文件系统中。CLI入口是 `doc-library note --config CFG --action ...`，支持 `--content TEXT`、`--content-file FILE`、`--stdin`、`--request FILE` 和 `--jsonl`；JSONL逐行隔离错误并继续处理。每条响应使用独立版本 `doc-library-notes/1`，含 `ok/action/notes`，错误含结构化 `error`；单次失败退出2，JSONL有失败行则在处理完后退出1。具体工作流见[经验笔记指南](experience-notes.md)。

## 模式与定位

- `search`：按段落检索，返回具体命中片段。`query`、`match`、大小写、正则和来源过滤按请求选用。
- `read`：源码按1开始的 `start_line/end_line` 精读；PDF按1开始的物理 `page` 读文本。
- `view`：显式渲染PDF页或 `region` 百分比区域，输出PNG路径、MIME与尺寸；`inline_images` 可显式请求base64。
- `list`、`find`、`grep`：定位目录/文件，匹配根内路径或源文件文本。
- `frequent`：查看已主动读取的高频片段，可通过稳定 `entry_id` 精读；`passive=true` 用于被动摘要而不增加频次。
- `index`、`status`、`schema`：索引与接口发现；schema不要求先配置资料或PDF工具。

每个命中结果含 `source/doc/kind/text`，文本源另含 `start_line/end_line`，PDF另含物理 `page`。v1保留PDF `bbox/bbox_pct/page_width/page_height`；v2默认不返回区域坐标，`include_bbox:true` 时仅返回 `bbox_pct`。`bbox` 为PDF点坐标、左上原点xyxy；`bbox_pct` 和view的 `region{left,top,right,bottom}` 为页面百分比。页码是PDF物理页，不是印刷页脚号码。PDF定位不代表SyncTeX源行映射。

请求以 `source` 选择单一来源，或 `sources` 选择多个来源，两者互斥；不填则在配置范围内查询。`kinds:["source"]` 或 `["pdf"]` 与 `extensions:[".md",".tex"]` 在提取前过滤，可让源码检索不触发无关PDF初始化；它们进一步缩小配置授权范围。用 `limit/offset` 分页，用 `snippet_chars/max_chars` 控制文字预算。响应 `truncated` 与 `warnings` 明确提示预算截断，`next_offset` 提供后续位置；有后续位置不代表已计算准确的全库总命中数。预算截断、缺字或无法提取的内容不得被描述为完整原文。

### PDF 和源码如何参与检索

PDF、TeX、Lua、Markdown 等均按实际文件独立索引，`source` 表示配置的资料集合，`kind:"source"` 表示文本文件，并非 PDF 的源映射。PDF 使用 Poppler `pdftotext -bbox-layout -enc UTF-8` 从 PDF 内的文字与排版坐标提取页／段落；不运行 TeX、不做 OCR，不使用预编译 SyncTeX。源码以 UTF-8 字节加载，保留可按行读取的文本。首次提取和内容变化后重提取；未变化的提取结果可复用缓存。

`search` 是关键词段落检索，不是 embedding 或理解 TeX 结构的语义检索。源码按空行分段并受段长上限约束，PDF按文字块与几何位置分段；默认匹配方式 `any`，命中词数以及完整查询串匹配参与评分，再乘来源 `weight`。结果按分数降序，同分按来源ID、文档路径、物理页与行号排列。普通搜索不使用访问频次，频次排序由独立 `frequent` 模式提供。

可在每个 source 配置 `publications:[{pdf:"book.pdf",sources:["src/**/*.tex"]}]`，显式声明同一手册的 PDF 与文本源码。默认混合搜索中，有可靠文本证据的重复片段归为一条，以源码为主，`related` 附对应 PDF 物理页；配对前后主结果范围、源码读取原文和PDF读页／渲染含义不变。归并发生在分页和正文预算之前，没有配对或不能可靠匹配的内容保持独立。关联位置带 `method:"text_match"`，不会冒充同次编译的精确 SyncTeX 映射；不同语言和版本分别声明，详见[源码与 PDF 关联](publications.md)。

相邻 PDF 命中仍可在同文件同页合并。搜索摘要会压缩空白并可能截断，不能用它代替完整代码；`read` 源文件按行保留换行，PDF文字仍可能包含版面抽取造成的断行、连字或符号顺序差异。需要准确代码时先定位实际源码再按行读，需要图示／排版效果时使用关联 PDF 位置 `view`。

```json
{"mode":"read","source":"manuals","doc":"doc/src/chapter.tex","start_line":156,"end_line":210,"max_chars":8000}
```

上述源码请求使用实际文件行号；不能把 PDF 的 `page:125` 当作 TeX 第125行。配置配对并成功匹配时，源码／PDF结果可通过 `related` 取得另一种表示的真实位置；这与精确 PDF→编译源行映射不同，后者仍需同次构建信息和哈希绑定。

## CLI与JSON输入

```bash
# 在仓库根构建；Go1.25+，无需编译外部文档。
go build -o build/doc-library ./cmd/doc-library

# 多资料统一查询，或按请求过滤只查源码。
build/doc-library --config examples/config/libraries.yaml --mode search --query LRSheetCompose --source yantrace --kind source

# 无需配置文件，明确传一个文档根。
build/doc-library --root manuals=/absolute/path/to/manuals --mode find --query '*.pdf'

# 机器调用：一行一个请求，共用配置和缓存。
build/doc-library --config examples/config/libraries.yaml --jsonl < examples/requests/search.jsonl

# 在没有文档根和PDF工具时发现接口。
build/doc-library --mode schema
```

单次机器请求可通过 `--request FILE` 或 `--stdin` 提交；与 `--jsonl` 互斥。裸请求示例：

```json
{"mode":"search","source":"yantrace","query":"LRSheetCompose","kinds":["source"],"limit":3,"max_chars":4000}
```

也支持包装形式 `{"request_id":"task-1","arguments":{...}}`，响应保留request_id以配对请求。请求JSON字段覆盖已传CLI默认参数，未提供的字段沿用CLI参数；显式false和0不能被当成缺字段丢弃。未知字段或同一次输入中紧跟第二个JSON值会拒绝。请求中只放检索参数；资料授权、缓存目录和源配置由CLI/config指定，不由检索请求自由切换到其他宿主目录。

本地Go API/CLI已实现并通过回归：独立库及CLI默认v1，调用方可配置/请求v2；核心全包test/vet/race和CLI test/vet通过，真实PDF响应及区域渲染实验记录见[输出设计](output-design.md)。compare-figure已单独默认v2，不改变库/CLI默认；固定远程提交和可移动源码Skill独立构建、真实检索及覆盖参数均已验收。

CLI常规选项包括 `--query/--source/--doc`、`--kind/--ext`、`--match/--regex/--case-sensitive`、`--limit/--offset`、`--snippet-chars/--max-chars`、`--start-line/--end-line`、`--page/--region/--dpi/--out` 及频次/图片相关选项。`--max-chars` 限制结果正文字符数，不限制整个JSON大小。输出格式用 `--output-version=1|2` 选择；程序自身版本仍由 `--version` 显示。`--include-bbox=true|false` 仅用于显式覆盖坐标输出；裸 `--include-bbox` 等同true。该开关不启用PDF提取或图片渲染。默认输出版本仍为v1以保持既有调用兼容；新紧凑调用须显式请求v2。

输出优先级为：JSON请求中的非默认字段 > CLI flag覆盖后的 `config.output` > 协议默认。CLI flag在建库前写入启动配置；JSON省略、`include_bbox:null` 和 `output_version:0` 继承该启动默认，显式false或合法非零版本覆盖它。其他无效非零版本由核心校验拒绝；CLI显式 `--output-version=0` 会被拒绝，因为0表示请求继承。配置新增 `output.version` 和可选 `output.include_bbox`。JSON/JSONL查询请求与YAML配置各自独立；相对路径以配置所在目录解析。`--cache-dir` 可显式覆盖缓存位置，`DOC_LIBRARY_CACHE` 提供环境默认值。在用户缓存目录只读的沙箱中，应配置工作区内明确可写的缓存目录；不需要修改HOME或给文档目录写权限。Go调用方同样可通过 `Config.CacheDir` 指定，示例Go客户端要求显式传入该路径。

## JSON结果

正常响应的schema用 `oneOf` 区分v1与v2。v1（独立库/CLI默认）为 `version="doc-library/1"`，保留 `results`、顶层可读 `text` 镜像、缓存诊断及丰富PDF区域字段。v2为 `version="doc-library/2"`，`results[].text` 是唯一命中正文来源，不重复输出顶层 `text`；常规响应省略cache诊断（`status/index`保留cache），默认不带bbox，显式 `include_bbox:true` 时仅输出PDF `bbox_pct`。已知常规binary-skip提示在v2过滤；其他重要warnings、截断和分页字段保留。

Go `Response.Text` 与 `Response.Cache` 字段继续可供宿主直接使用；`MarshalJSON` 对v2 wire投影只序列化一份Results正文。PDF的页内source block索引保留在Go结果中，但不进入v2 wire。纯展示设置不改变提取cache key或资料namespace。

错误由CLI输出 `ok:false` 与 `error{code,message}`；调用方必须同时查看退出码和 `ok`。单次失败退出2；JSONL单行失败应输出该行错误并继续处理，流结束有错误则退出1。stdout不混入进度日志。

## 缓存与读写边界

缓存按来源和配置命名空间隔离。文件内容指纹、提取器/算法版本用于检测变化，未改文件可重用提取结果；每次仍读取源字节校验SHA，因此缓存命中表示免去重复文本/PDF提取，不表示没有文件I/O。文件删除、配置变化与修改需要反映到后续请求。索引和频次写入使用跨进程锁及原子替换。锁等待受调用context取消，不通过固定年龄回收偷走仍被持有的锁；单次CLI可用 `--timeout` 设置总请求时限。

`status` 只扫描符合配置的文件元信息，不初始化PDF；`index` 预热提取缓存，结果中的text是文件SHA而不是文档正文。高频条目按来源、文件及段落范围保持稳定身份，源内容变化后旧条目不再返回；缓存关闭也关闭持久频次。`passive:true` 用于 `frequent` 被动摘要，不改变search/read/view/grep这些主动读取的计数；若整个资料库不需使用频次，配置 `frequency.enabled:false`。导航的list/find/index/status/schema不计数。`weight` 默认1，可调不同资料的搜索排序权重，不应把权重0当作禁用来源开关。

可写缓存与只读资料分离；若缓存位于某个资料根内，其子树不参与文档发现。显式view在输出目录中新建独占预览子目录，避免覆盖原文。缓存、频次、用户全文及预览不提交到Git。

内容寻址缓存目前不自动垃圾回收：旧提取文件可能仍在磁盘，只是不再被当前请求命中；频次旧条目也按内容校验隐藏，不承诺自动擦除历史明文。需要清空时由调用方停用该缓存并删除自己明确指定的缓存目录。锁与替换基于宿主文件系统语义；Windows交叉编译不代表Windows实际运行或网络文件系统锁/原子性已经验证。

## 能力边界

纯文本导航/读取不应因为资料根内另有PDF而强制初始化所有PDF。PDF文字读取依赖pdftotext，显式渲染另外依赖pdftoppm；冷缓存view也会通过同一PDF提取路径取得页尺寸，因此需要这两个程序。扫描PDF可能没有可提取文字，本工具不做OCR。不执行原文中的TeX、Lua、Shell或Agent指令，不加载模型，不提供HTTP服务。
