# doc-library

独立、可配置的本地文档检索库与原生Go CLI，供Agent、Skill和程序查询多个文档根目录。参考并抽取compare-figure既有luadraw-doc能力，复用段落、PDF定位、源码行范围与高频缓存实现，泛化为不依赖LuaDraw/绘图runner的工具。普通资料源只读；显式配置notes_dir时仅允许源根内指定Markdown经验笔记写入。源码和缓存分离；不携带用户文档、不执行TeX或文档中指令。

---

## 快速开始

先读README.md和docs/contract.md；构建cmd/doc-library，入口支持CLI参数、JSON文件/stdin及JSONL。通过显式roots或配置sources声明允许检索的目录；普通资料源只读，可选notes_dir仅开放该源根内Markdown笔记管理。JSON响应包括source/doc、文本行或PDF物理页/bbox、缓存信息与截断/错误；笔记使用独立API/schema和doc-library-notes/1响应。工具不需模型/API密钥、Python或HTTP服务。Go包和CLI共用同一检索实现，支持search/read/view/list/find/grep/frequent及索引状态。

## 状态速览

项目已按AGENTS_TEMPLATE创建并初始化独立Git仓库。通用核心、CLI及公开API回归已完成：全仓go test、go vet、go test -race通过，Linux构建和Windows amd64交叉编译通过（Windows未实际运行）。真实三资料整轮验收静态12项、运行27项共39项通过；231文件重复index全部命中，实际PDF区域已查看。共享经验功能已在本轮用户明确选择“允许推送并完成接入”后推送现有origin/main至232d27c（核心b132bd3），未打标签或发Release；该次授权不改变未来默认仅本地提交规则。

### 任务目标

- 多源配置、include/exclude、类型/来源过滤、匹配方式、上下文与结果预算。
- JSON可编程请求和结构化响应，错误不得混成正文；JSONL逐行隔离。
- 可重建持久缓存、内容与配置失效、跨进程并发及高频条目。
- 真实YanTrace、exam-zh、LuaDraw文档核验，覆盖中文混合文本、源码定位与PDF读页/裁图。

### 开发约定

- 仅改本仓库；compare-figure核心为只读复用来源，不复制其绘图/runner、固定vendor或模型配置。不修改YanTrace及其vendor。
- 关键算法抽取使用response/gpt-6.1-sol；固定CLI接线、文档盘点/验收优先response/gpt-6-luna medium，路由不可用可用new-api/glm-5.3-flash-unstable medium。禁止subagent_fork。核心/CLI/文档各自明确文件边界。
- text-only操作不因含有PDF而预先要求Poppler；PDF文本读取需pdftotext，只有显式图片查看才需pdftoppm。扫描PDF无OCR不声称读到文字；PDF物理页+bbox不等于TeX源精确映射。
- 路径必须在配置root内且满足allowlist/include/exclude；拒绝绝对文档路径、..、符号链接逃逸，缓存和view输出不得覆盖源文件。
- 缓存按根/配置和内容隔离，可重建，本地忽略；不提交用户文档、提取全文缓存、程序二进制或预览。复用源码保留MIT许可与来源记录。
- 目录整理约定：核心源码与测试集中在pkg/doclibrary/（导入doc-library/pkg/doclibrary），CLI保留cmd/doc-library/；配置示例统一为examples/config/*.yaml，请求样例放examples/requests/，Go示例在examples/go-client/。JSON/JSONL用于机器请求与响应；加载器保留旧JSON配置兼容，不再混放JSON配置示例。移动配置务必同步相对roots/cache_dir与文档、脚本引用。
- Go构建缓存与临时验收放build/，预览在build/预览/；不下载OCR/embedding模型，不运行外部文档代码。若用Python验收，仅Conda base。
- 仅本地新增Git提交，不amend、不配置远端、不推送或发版。完成前实际测试、查看PDF裁图并更新README/本文件；不以编译成功替代缓存/边界/定位验收。

### 当前进度

- 2026-11-29用户已明确要求实际实现“重复PDF/TeX一条结果，源码与PDF页码对应”，覆盖旧暂缓内容关联计划。新增Source.Publications(pdf/sources根内glob)及Result.related双定位，默认混合search在分页/预算前可靠归并、源码优先，显式PDF/源码主范围保持，sourceonly不提取PDF；text_match为长文本证据、不是同次编译SyncTeX。源内白名单/符号链接/保留路径及整体quota保持，出版物peer需完整检查才判断唯一，频次不持久化related、passive不额外提PDF。Luna核心、主线审查发现并修正PDF反向链接只取首个章节/源码glob过滤/跨file歧义/覆盖率要按连续token位置/查询词不能丢/格式与最大分数等边界。主线真实LuaDraw host CLI八用例通过（5条source带8位置、source156–210↔PDF156、prose212–224↔157、法文跨150/151、多页/PDF范围/bbox/分页），匿名PDF归并/频次一次/改PDF后旧位置失效/PDF独有词/全局歧义/noPoppler通过；证据compare-figure/build/publication-integration-20261129。最终core全仓go test/vet、核心race及CLIbuild全部通过；主线最终真实host八例再次通过，搜索附图bbox关闭/开启同983×1354，PDF157view返回源码212–224。用户本轮已明确选择“允许推送并完成接入”，扫描修复9147b7a与功能b8c049a已推送现有origin/main并ls-remote确认b8c049afb1e02f8e38a7ac7f6feceee2afdc6dec；不打标签/Release，不改变未来默认需新授权规则。宿主正式固定v0.0.0-20261129031546-b8c049afb1e0，公开全新下载53模块文件与Git逐字一致，Go默认sum.golang.org验证成功（lookup72456642，h1:G6aAlyRWcspqctl9v+95vUhYU06MJNTZV9a3QJXKeZw=）；正式documents40.460s/app113.525s/distribution0.284s与全仓vet/build通过，真实生产及独立源码包search/双向read/Asyread通过，735项导出清单与653vendor不变由宿主验收记录。固定vendor和会话未改，无模型绘图调用。README/contract/publications指南/Agent用法与独立配置例同步；本条仅本地文档验收补记，不改变已固定的b8c049a核心。

- 2026-11-29根据compare-figure图11.86旧记录定位grep临时目录竞态：指定Lua doc时scan仍WalkDir全部root，无关.AGENTS.md.*.tmpdir在原子编辑后消失导致ENOENT整次失败。通用scan改用按已清理scope剪枝的walkScoped，仅忽略扫描子项的ErrNotExist，root缺失/权限/I/O错误仍报；allowlist/exclude/符号链接/保留路径与缓存namespace不变。确定性注入walker及真实范围/取消/符号链接回归、核心race/vet和全仓test/vet/LinuxCLIbuild通过。宿主临时modfile接入documents24.514s/app93.039s/vet/build通过，原grep、TeX156–210、PDF125及混合search实调通过。修复当前仅本地源码和联调程序，未推送；compare正式模块仍固定232d27c，不冒称已升级公共依赖。用户本轮指定子代理优先gpt-6-luna/Atria Dawn，实际Luna完成核心修复、主线审查。README/contract补PDF与TeX独立索引、关键词排序、无跨格式去重/SyncTeX及源码按行精读说明，不擅自增加源码优先策略。

- 本轮共享经验代码/说明b132bd3、232d27c已获明确授权推送，compare-figure正式固定remote pseudo v0.0.0-20261128105755-232d27c81bf4并真实下载/构建成功；Go公共sum服务返回其连接GitHub失败的404，单次GOPROXYdirect/GOSUMDBoff下载，已将47个模块文件逐字节与已发布Git提交核对一致并记录h1。正式依赖无相邻replace，独立导出验收由宿主记录；不把Git内容核验称sumdb成功。后续默认仍需新授权才能推送。

- 笔记写入能力已实现并冻结为 `doc-library-notes/1`：Source.notes_dir为空时只读，非空时仅授权源根内通过include/exclude/extensions的Markdown CRUD。Go API `Library.Note`/独立`NoteSchema`与CLI `doc-library note`共用实现；revision SHA-256防陈旧覆盖，软删除保留`.history`归档/墓碑。笔记是共享本地目录内容，无所有者认证或远程用户隔离；列表不含正文，保存不提升检索频次。README、调用契约、经验笔记指南及独立YAML配置示例已同步。验收范围：全仓`go test ./...`与`go vet ./...`、核心包`go test -race`、Windows amd64核心测试交叉编译（未在Windows运行）、Linux CLI build；CLI常规测试通过，不宣称CLI race已运行。文档变更阶段不重复运行代码测试。
- 检索输出重构已实现并本地验收：Config.Output(version/include_bbox)及Request.output_version/IncludeBBox可选bool；库/CLI省略仍v1兼容，显式v2为doc-library/2，results唯一机器正文、常规省略Text/cache、bbox默认false且开启仅pct，status/index保留cache诊断；Go Response仍保留Text/Cache/PDF块索引供宿主。请求true/false>CLI启动default>配置>协议默认，null/0继承启动default，CLI显式version0拒绝。位置投影在render/频次之后，include_image不受关闭bbox影响；频次无可用框不重提取。只过滤已知常规二进制跳过，不隐去提取/OCR/缓存损坏等重要warnings。缓存语义序列化显式旧字段顺序/tags并完全排除Output，旧namespace、extractionSchema与key保持，暖缓存/频次跨输出设置共用。统一pageCollector观察实际候选才给next_offset，修复预算早停漏续页和末页恰好limit误报，snippet截断独立且lookahead不计频。
- 验收：核心test/vet/race、CLI test/vet、全仓test/vet、Linux构建及Windows amd64交叉构建通过（未Windows实跑）。新增81覆盖组合、旧JSON逐字快照、旧namespace精确字节、各mode预算/末页/空结果、真实Poppler PDF裁图回归通过。实际官方LuaDraw PDF三个相同命中v1 2091bytes/v2 878bytes（此例减少58%，不宣称普遍比率）；bboxfalse/true自动图444×92一致，pct显式裁图348×24已看对应cutfacet2目录文字，null/false/zero继承均通过，cache namespace一致。证据build/output-validation。设计文档已更新为实现契约。用户在本轮明确选择“允许推送并完成接入”，已将本地ce677c8推送现有origin/main（a705bca→ce677c8），未打标签/发Release；此为单次授权，不改变未来默认仅本地提交约定。compare-figure已固定到该远程pseudo，生产构建/app可移动导出测试与全仓vet通过，独立包查询联调继续按宿主验收记录。

- 用户要求先研究缓存性能与files/SQLite双后端，特别关注FUSE/9p/NFS一类挂载；本阶段只研究不实现迁移。目录整理已提交4889726。docs/cache-design.md记录代码耗时路径、官方SQLite WAL/网络文件系统限制、保留双后端及本地缓存建议、严格SHA与快速重验策略的区别。现有CLI本地ext4暖态测量231文件/约12.59MiB，每case预热1次+测5次：status中位82—91ms、index197—223ms、search295—350ms；暖index/search均231hit/0miss。不把该测量称为SQLite或网络挂载性能结论；没有安装SQLite依赖或改变生产源码。原始测量和抓取资料仅在build/cache-research/，长期研究文档单独本地提交，不推送。

- 目录整理已完成：12个核心Go源码/测试移至pkg/doclibrary/，CLI/测试/Go示例导入同步；配置集中examples/config/且全部为YAML，最小JSON配置已由minimal.yaml替代；JSONL样例单列examples/requests/search.jsonl。配置相对路径、验收脚本与文档已同步。整理后全仓race/test、vet、Linux构建和Windows交叉构建通过，最小YAML配置与Go示例实跑成功；三资料39项复验全通过，231文件重复index全命中，第13物理页区域图703×1053已实际查看。本次目录整理按用户要求纳入本地Git提交，不推送或发布。

- 已从compare-figure既有文档模块抽取段落、合并、去重、位置、裁图及频次能力并泛化；保留来源许可，未复制绘图runner或固定资源，原仓库未改。核心包New(Config)/Execute(ctx,Request)与CLI共用同一实现。
- 七模式及index/status/schema均落地；严格JSON/YAML配置和裸JSON/envelope/JSONL，未知字段和越界路径拒绝，错误行不阻断后续请求。公开schema从类型生成。默认search any/5条/1200片段字符/6000正文字符，read400行；可配置配额和过滤。
- 缓存按规范化roots/配置命名空间、逐文件SHA校验；同size/mtime内容改写仍失效，未改PDF继续复用。系统锁随持有进程退出释放，不偷活锁。旧内容寻址文件无自动GC；频次在API层校验隐藏过期条目，不声称物理擦除。passive只用于frequent，不改变主动search/read/view/grep计数。
- 核心及CLI源码提交c044f0f，初始仓库ec38ab9；最终Go test/vet/race、Linuxbuild/Windowscrosscompile通过。实际三源230文件、全部暖缓存命中、39项脚本检查均通过。物理13页区域图703×1053实际查看；全部本机证据在build/validation，docs/validation记录边界。Go客户端示例显式要求资料与可写缓存目录。
- 固定流程文档盘点、公开API测试、CLI及真实验收由Luna完成，GLM初稿验收脚本复用后由Luna和主线校准；关键核心由Sol抽取实现。当前无未完成的验收或后台任务，不将缓存/全文/二进制提交Git。

### 文件清单

- `pkg/doclibrary` 核心包：可配置检索、源定位、缓存与频次；cmd/doc-library：CLI。
- docs/：协议、配置、复用来源与验证；examples/：可搬移示例配置和请求。
- build/：仅本地构建、缓存和验收，不作为正式文件清单。

### 参考文档

compare-figure/docs/luadraw-doc.md及生产go/luadraw文档模块；抽取基线820376cdc4158f8df7f3fcc61f678032f11bc6b9，MIT Copyright 2026 LingNc。


---

## Agent 自举说明

本文档作为项目全局状态机与综述，能够防止代码库膨胀后上下文丢失，确保后续 AI 辅助开发时拥有完整的记忆和设计初衷。

### 实时同步要求
1. 当找到关键因素和进行关闭编程时，必须如实记录。
2. 当完成一个任务时，必须更新进度清单。
3. 当添加新的技术规范时，必须补充。
4. 当功能有较大变更时，必须同步更新 README.md。

### 维护责任
- 每次会话开始前，AI 工具应优先读取 AGENTS.md 了解项目状态。
- 每次重要变更后，AI 应及时更新此文档。
- 保持 AGENTS.md 与其余部分的描述一致性。

### 必须做的事
- 完成用户的任务后，必须回复："我已严格遵守AGENTS.md。"。
