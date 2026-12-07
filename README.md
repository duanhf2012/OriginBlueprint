# OriginBlueprint 中文使用手册

> 本文是 OriginBlueprint 编辑器和 Go 执行库的唯一权威使用说明。行为以当前源码和测试为准。

## 1. 文档定位与阅读路线

OriginBlueprint 包含两个相互配合、但职责不同的部分：

- 蓝图编辑器：创建节点、连线、变量、函数图和蓝图文件。
- Go 执行库：加载节点定义与蓝图文件，编译为 VM 程序并执行。

按目标选择阅读章节：

| 目标 | 建议章节 |
| --- | --- |
| 快速加载并执行已有蓝图 | 3、8、9 |
| 新增普通业务节点 | 5、6、8 |
| 新增 RPC、定时等待等异步节点 | 10、11、13 |
| 理解函数、变量和循环恢复 | 7、11 |
| 生产接入与上线检查 | 9、13、15 |
| 排查错误或查看接口 | 15、16 |

当前能力边界：

- 当前执行器是 Go VM，保存每次 Execution 的 PC、流程栈、循环栈和函数调用栈。
- Core 提供可执行的 `Delay`、`Create Timer` 和 `Clear Timer`；宿主也可用 `SetTimerScheduler` 接入自己的时间轮。
- RPC、消息队列等其他业务异步操作继续通过自定义节点的 `YieldHandle` 接入。
- Actor 不是 Core 依赖，只是宿主事件循环的一种 Dispatcher 适配方式。
- File、DataFrame/Table、Dict 运行时类型已经删除。
- 旧的 `SetTimerByFunction`、TimerHandle、Pause/Query 等节点已从节点库移除；旧文件中的定义仍按 legacy 内容保留，不会在打开和保存时静默丢失。

## 2. 架构和核心概念

### 2.1 数据链路

```text
nodes/*.json
  -> 编辑器节点库
  -> 用户创建 .obp/.obpf 或编辑旧 .vgf
  -> Go Registry 加载节点定义
  -> CompileGraph 编译共享只读 CompiledGraph
  -> Blueprint.Create 创建图名与生命周期实例
  -> Blueprint.Start/Do 创建带独立局部变量的单次 Execution，并按需访问实例共享变量
  -> VM 执行或 Yield 后等待恢复
```

### 2.2 对象职责

| 对象 | 职责 | 是否可共享 |
| --- | --- | --- |
| `Registry` | 节点名称到 `NodeDefinition` 的映射 | 初始化/编译阶段使用 |
| `NodeDefinition` | 节点工厂、输入输出端口模板 | 编译后只读共享 |
| `CompiledGraph` | 编译后的程序、入口、函数和变量定义 | 可被多个实例共享 |
| `GraphInstance` | `Create` 产生的图名身份、生命周期和显式实例变量 | 由 `Blueprint` 管理，同一实例的并发执行可共享 |
| `Execution` | 一次入口调用的状态、局部变量、结果和取消生命周期 | 每次调用独立 |
| `Graph` | 单次 Execution 的运行上下文 | 禁止跨 goroutine 复用 |
| `YieldHandle` | 一次异步挂起的一次性恢复句柄 | 只能成功恢复一次 |

`Blueprint` 是并发安全的外部 facade。`CompiledGraph`、`ExecNode` 和 `NodeDefinition` 只读共享；单次执行状态不能写回这些共享对象。

## 3. 五分钟快速开始

### 3.1 准备目录

```text
myapp/
  nodes/             节点定义 JSON
  blueprints/        .vgf/.obp/.obpf
```

`Blueprint.Init` 会递归读取节点定义目录中的 `.json`，但会跳过名为 `json` 的子目录；蓝图目录会递归读取 `.vgf`、`.obp`、`.obpf`。

桌面编辑器按“内嵌节点库 → 编辑器可执行文件同级 `nodes/` → 当前工作目录 `nodes/` → 已打开工作区 `<workspace>/nodes`”的顺序合并节点定义，后面的来源按相对路径覆盖前面的同名文件。打开或切换工作区时会自动刷新节点库，F5 的 `target.go` 校验使用相同来源；新增或修改 JSON 后，在编辑器“文件”菜单选择“刷新节点库”，无需重启编辑器。

### 3.2 初始化并执行同步蓝图

```go
package main

import (
    "fmt"

    bp "github.com/duanhf2012/OriginBlueprint/engine/go/blueprint"
)

type HostModule struct{}

func (*HostModule) TriggerEvent(graphID, eventID int64, args ...any) error {
    return nil
}

func main() {
    module := &HostModule{}
    engine := &bp.Blueprint{}
    if err := engine.Init("./nodes", "./blueprints", module); err != nil {
        panic(err)
    }
    defer engine.Close()

    graphID := engine.Create("battle_ai")
    if graphID == 0 {
        panic("blueprint not found")
    }
    defer engine.ReleaseGraph(graphID)

    returns, err := engine.Do(
        graphID,
        bp.EntranceIDIntParam,
        bp.PortInt(10001), // 对象 ID
        bp.PortInt(7),     // 参数 1
        bp.PortInt(9),     // 参数 2
    )
    if err != nil {
        panic(err)
    }
    fmt.Printf("returns=%+v\n", returns)
}
```

`Create` 的参数是图名，不一定是文件名。新格式优先使用文档的 `graphName`；旧格式通常使用去掉扩展名后的文件名。

### 3.3 返回值不是固定为空

`Do`、`DoContext`、`Execution.Result` 返回 `PortArray`。蓝图执行到 `AppendIntReturn`、`AppendStringReturn` 等返回节点时，会按执行顺序追加结果；图中没有返回节点时才会得到空数组。

```go
returns, err := engine.Do(graphID, entranceID, args...)
if err != nil {
    return err
}
if len(returns) < 2 {
    return fmt.Errorf("blueprint returned %d values, want at least 2", len(returns))
}
skillID := returns[0].IntVal
targetID := returns[1].IntVal
```

`ArrayData` 包含 `IntVal`、`FloatVal`、`StrVal`、`BoolVal`。调用方必须按照蓝图返回契约读取对应字段，不要通过“非零字段”猜测类型。

## 4. 蓝图编辑器基础使用

### 4.1 常用操作

- 在节点库双击或拖拽节点到画布。
- 在画布右键搜索节点。
- 普通单击节点会切换为单选；按住 `Ctrl` 单击可累计多选。拖动已框选节点中的任意一个会移动整组，仅单击而未拖动时会收束为当前节点。
- 从输出端口拖到类型兼容的输入端口创建连线。普通 Exec 输出再次连接时以新连线替换该端口的旧连线，并作为一次操作支持 Undo/Redo；载入已有 legacy `.vgf` 时不会自动删除历史 fan-out，需要保留原图并由用户显式修正或插入 Sequence。
- Exec 输入允许多个上游执行分支汇入；任一上游到达时都会执行该节点。数据输入仍只允许一个生产者。
- 选中连线后按 Delete/X，或右键删除连线。
- `Ctrl+C/X/V` 复制、剪切、粘贴；`Ctrl+Z/Y` 撤销、重做。
- `Ctrl+A` 全选，`Ctrl+D` 取消选择。
- 变量拖到画布创建 Getter，`Alt+拖拽` 创建 Setter。
- 修改 `nodes/*.json` 后使用“文件 → 刷新节点库”，并检查状态栏是否报告 JSON 错误。
- 使用 `.obp` 保存普通图，使用 `.obpf` 保存函数图；旧 `.vgf` 打开和导出需要保留兼容信息。
- “文件 → 打开目录”切换到**不同**工程目录时会先关闭所有已打开的蓝图（节点定义随目录整体替换，旧蓝图可能无法正常显示）；有未保存修改时会先弹确认，取消则放弃切换。重新打开当前目录或刷新工作区不会关闭。
- **配置表引用（skillId 等 ID 字段防错）——表元目录 / 批量导入 / 数据集管理**：节点参数绑定的是**数据集**而不是物理表：数据集 = `显示名 + 来源物理表(file+sheet) + 表头识别规则 + 行筛选`，存于 `originblueprint.obproj` 的 `configTables.datasets[]`（每项含 `key`/`name`/`file`/`sheet`/识别字段/`filter`）。**key 是稳定标识**（nodes/*.json 与 .obpf 里 `ref` 存的值，创建后不变），**name 是可随时修改的显示名**（节点下拉显示它）；**一张物理表可派生多个数据集**——典型场景是同一张枚举定义表按“枚举名列关键字”筛选出多段枚举，分别绑定不同输入参数。菜单分四项：
  - **设置表元目录…**：维护**多个**表元目录（浏览添加/删除，工程内目录自动存为相对路径），所有可导入的表只从这些目录获取。
  - **批量导入…**（快速路径）：扫描表元目录列出全部表（行数、识别出的 id/名称列，“全部/已导入/未导入”视图 + 表键/文件名/sheet 名模糊搜索 + 全选/全不选）；勾选未导入的表后该表行出现**识别设置**按钮，展开即可**单独配置这张表**的表头识别（id/名称表头所在行 + 关键字，留空沿用通用默认）与筛选（内容筛选/ID 范围/ID 比较 + 指定列定位），带全量数据预览实时显示“匹配 N/M 条”，保存时随数据集一起写入。已有数据集的表勾选框只读（提示到“数据集管理”编辑），避免批量界面误删。
  - **数据集管理…**（精细配置主入口，左右分栏）：左侧数据集列表（显示名·来源·条数·缺失警告，搜索 + 全部/缺失视图；**修改未保存的数据集名称旁显示 ●**，保存按钮显示未保存处数，关闭时若有未保存修改会先确认），右侧详情——显示名（可改，**必须唯一且非空，保存时校验并定位到违规项**）、来源表（可下拉重绑）、数据集 ID（只读）、表头识别（id/名称的表头所在行 + 表头列所含关键字，0 或留空沿用通用默认）、**筛选**（内容筛选（全部列/仅 id 列/仅名称列/指定列——按“筛选列表头所在行 + 筛选列表头所含关键字”定位任意列后按包含文字过滤）/ID 范围/ID 比较）与**全量数据预览**（预览不应用筛选，筛选命中即时刷新显示“匹配 N/M 条”）。操作：**从表新增**（下拉选表元目录里的物理表）、**复制**（一表多集核心：复制后改显示名、改筛选即切出同表另一段）、**删除**。两个配置表对话框均只能通过底部按钮关闭、支持标题栏拖动与右下角缩放，列表区域独立滚动。
  - **刷新配置表**：Excel 改动后重载全部数据集。
  识别规则为“表头所在行 + 表头列所含关键字”：id 列与名称列各有独立的表头行号（默认同为表头行；数据从两个表头行中较大者的下一行开始），关键字逗号分隔多个、任一命中即匹配（不区分大小写）；仅保留 id 为数字的行（空/非数字行自动跳过，重复 id 不去重、原样保留）。**每个数据集保存的筛选在加载内存时生效**——启动与“刷新配置表”时按数据集解析来源表（同一文件只解析一次），只有筛选命中的行（连同筛选列如备注列的内容）进入内存索引；数据集管理里的预览显示全量数据便于调整筛选。**来源文件找不到时数据集保留**（显示“未找到来源文件”，配置只增不删；换回包含对应文件的目录后自动恢复），因此 A 配置好的工程共享给 B 后，B 只需把表元目录改成自己电脑上的位置即可继续使用。旧版 `.obproj` 的 `configTables.tables[]` 清单打开时自动迁移为数据集（key 沿用旧表键，已有节点 ref 引用不受影响）。引用选择控件的搜索支持三种形式：纯文本包含（id 或名称）、ID 范围（如 100-200）、数值比较（如 >1000）。int 类型的输入参数可在“模块库右键 → 编辑节点注解 / 编辑函数注解”中直接指定**关联数据集**（下拉显示数据集显示名，保存写入 nodes/*.json 的 `ref` 字段或 .obpf 签名端口的 `ref` 字段，画布上已有节点即时热更新控件），也可手工在节点 JSON 输入口加 `"ref": "数据集key"`。关联后画布上该输入变为**引用选择控件**：静态显示为「**id:名称**」（如 `3:不能召唤`，id 前置便于对表；未命中回退纯数字 id），**总长度上限 14 个中文字宽（约 168px，含 id 前缀），超出截断加省略号，悬停可看全名；输入框宽度按该文本自适应**。点击进入搜索态即**全选当前显示文本**（直接输入 id/文字整体替换，无需先删除；同虚幻引脚 `SelectAllTextWhenFocused` 惯例），下拉同时展开**全量条目（最多 30 条，超出显示截断提示）**并把当前值行高亮滚入视野；输入文字后按查询过滤（id 或名称包含、ID 范围如 100-200、比较如 >1000），**删除到空即回到全量列表并默认高亮第一行（通常是 id 0，回车即选中）**；输入法组字期间的按键（含回车确认候选）不会触发提交。**↑/↓ 在下拉中循环移动键盘高亮（从当前值行起步），回车选中高亮行；未用方向键时回车按输入文本提交——整名精确命中按该行 id 入档，`id:名称` 形式的输入按前缀 id 入档——Esc 取消**。搜索态的系统代填文本显示为灰色以区分用户输入；未改动直接失焦/回车不会改值。**静态显示用颜色区分内容来源：解析出的名称用高饱和青色加粗显示（同虚幻 int 引脚的青色系，与近黑色保持明显色相差），手输的原始 id 为常规黑色（未命中时另加红框）**。悬停显示 id·名称·数据集，下拉每行也同时显示 id 与名称；ID 在数据集中不存在时标红，但值保留、不阻断保存。**存档始终是原始数字 id，显示仅用于阅读**。
- 工程设置文件为 `originblueprint.obproj`（面板布局、文件浏览器状态、配置表规则等）；旧版 `originblueprint.project` 在打开工作区时会自动迁移为 `.obproj`（原文件保留，可手动删除）。
- **双击 `.obproj` 打开工程**：Windows 下程序启动时会把 `.obproj` 关联到当前程序（写入当前用户的注册表 `HKCU\Software\Classes`，无需管理员），之后在资源管理器双击任意工程文件即可启动本程序并直接打开对应工程目录。开发模式（运行于临时目录的二进制，如 `wails dev`）不会注册关联，避免指向临时产物；关联指向的是当时运行的程序路径，换安装位置后首次启动会自动更新。
- **画布编辑两件套**：**注释便签**——选中节点按 `C` 创建并自动包住选区（同虚幻），画布工具栏「🗒＋」也可创建空便签；多行文本、双击进入编辑、右下角缩放、Delete 删除（节点保留），**拖动注释框时完全在框内的节点跟随移动**，随文档 `comments[]` 字段保存（引擎不消费、严格解析容忍）；**画布内搜索**——`Ctrl+F` 打开浮层，按节点标题/类型/函数 ID/参数值/注释文本搜索，点击结果居中定位并选中。
- **宏（引用语义的可复用逻辑块，专属扩展名 `.obpm`）**：`.obpm` 是纯身份标签（格式与 .obp 完全一致），创建时分配稳定**宏 ID（macroId）**。目录右键「**新建宏**」创建空宏；编辑好从入口开始的完整逻辑后保存。**模块库按「宏/父目录名」分类列出全部 .obpm**（分类即文件所在子目录），点击/双击/拖入画布 = **插入宏引用**；文件浏览器右键 .obpm 也有「**作为宏插入当前图**」。引用图**不复制任何节点/连线/变量**，只保存 `macroRefs[]`（宏 ID + 外框 + 边界连线），宏内容以 .obpm 源文件为准：**修改源宏并保存后，所有引用图自动更新**（已打开的图立即热更，未打开的图下次打开/编译时取最新）。编辑器中宏以「宏：宏名」注释框 + 框内**只读镜像节点**（带「宏」徽章、虚线边框）呈现；**宏在图中不可修改、不可拆分**：镜像不可单独选中/拖动/删除，点击镜像即选中宏框，仅支持**整体移动**（拖动宏框，框内镜像跟随）与**整体删除**（选中宏框按 Delete，可撤销）；外部节点与镜像端口连线即**宏边界**，随文档保存并在编译期内联。Go 编译库在**编译期内联**展开宏引用（引擎 `Init/HotReload` 目录加载时按 macroId 解析 .obpm；变量同名同类型合并、同身份入口自动去重合并、支持嵌套宏与循环引用检测），服务器**热更（HotReload）后引用图立即采用新宏内容**。重复 macroId 报冲突；引用的宏不存在时报“not found”。引用图必须保存为 .obp（legacy .vgf 无法承载 macroRefs）。引用查找会扫描 .obpm。宏名（显示名）独立于文件名，可在详情面板编辑；**宏分类**同样在详情面板编辑（下拉选择已有分类或自由输入，存文档 `macroCategory` 字段；未设置时按文件所在父目录归类），改名/移动文件/改分类均不影响引用关系（锚点是宏 ID）。
- 节点“说明”和输入口悬停提示统一在模块库中维护：右键节点选择“编辑节点注解”，保存后写入 `nodes/*.json` 节点定义（需先打开工作区），对所有蓝图全局生效。悬停节点标题显示说明，悬停输入口显示对应提示；选中节点时详情面板只读展示说明。若定义来自内建文件，保存时会在工作区 `nodes/` 下生成覆盖副本。输入口提示对应 JSON 输入口对象的 `tip` 字段；节点说明对应 `description` 字段。模块库中右键函数占位项选“编辑函数”可打开对应函数蓝图；右键工程函数（来自工作区 .obpf）选“编辑函数注解”可维护函数用途说明和输入/输出参数说明，说明保存在函数蓝图的 `functionDescription` 与 `functionSignature.*.description` 字段中，悬停函数调用/入口/返回节点及其参数端口即可查看。图内函数（当前蓝图自带）没有独立文件，不提供该入口。

### 4.2 连线规则

- Exec 端口只连接 Exec 端口。
- 多个 Exec 输出可以汇入同一个 Exec 输入；一个普通 Exec 输出不能直接连接多个目标，需要按顺序执行多个目标时使用 Sequence。
- 数据端口应保持相同类型；编辑器只对少量明确转换提供自动转换。
- 数据流描述“取值来源”，执行流描述“执行顺序”。数据连线本身不会保证有副作用节点已经执行。
- 有副作用的数据生产节点必须接入执行流，再由后续节点读取其输出。
- 新格式禁止数据依赖环、非结构化 Exec 环和绕过结构化循环的 break 回边。

### 4.3 变量和函数

- 变量未写 `scope` 或写为 `execution` 时属于单次 `Execution`；每次 `Do/Start` 都从默认值重新初始化。所有已有 `.obp` 因未声明 scope，继续保持这一局部语义。
- 普通图可将变量 scope 设为 `instance`。它由 `Create` 返回的 `graphID` 持有，同一实例的多次及并发 `Do/Start` 共享当前值；不同 `graphID` 互相隔离，`ReleaseGraph` 后清除。
- 实例变量的单次 Get/Set 使用实例级短时 `RWMutex` 并复制复合值，不会锁住整次执行或 Yield。`Get -> 计算 -> Set` 不是一个原子事务，并发结果允许互相覆盖；需要原子累加或 CAS 时应使用专用业务节点。
- 同一 Execution 发生 Yield 后恢复时继续使用原变量槽位，不会重置；函数图每次调用仍有自己的局部变量。
- 函数图变量只能使用局部作用域；跨实例、跨进程或重启后仍需保留的状态仍应放在宿主对象、数据库或缓存中。
- 变量名称使用 UTF-8，可直接使用中文；名称不能为空，同一蓝图内不能重复。原生 Getter/Setter 通过稳定变量 ID 关联，编辑名称时画布上已有节点的标题和端口标签会实时更新，不会重建节点或改变连线与位置；Go 编译器和运行时同样支持中文变量名。
- 变量分组只用于编辑器内组织变量，不参与运行时语义；局部与全局变量各自维护分组，可使用相同的分组名称。两栏分别提供新增变量和新增分组操作；变量切换作用域时优先进入目标作用域中的同名分组，否则进入 Default。删除分组只影响该分组中的变量，并把它们移动到对应作用域的 Default。
- 变量可直接拖到同一作用域的其他分组，或拖到局部/全局标题区域进入对应 Default；该操作不改变变量 ID 和文档中的变量顺序。跨局部与全局拖动属于作用域变更，必须确认后才会同时更新 `scope` 和目标 `groupId`。局部转全局后同一实例并发执行共享当前值；全局转局部后新执行从默认值初始化。函数图拒绝拖入全局区域，`.vgf` 转为全局变量后必须另存为 `.obp`。
- 旧 `.obp` 中没有 `variableGroups[].scope` 的分组会按实际变量推断作用域：只含局部或全局变量时归入对应栏，同时含两种变量时拆分为两个同名分组，空分组归入局部栏。旧 `.vgf` 的变量 `group` 迁移为局部分组，并在导回 `.vgf` 时按当前变量与分组状态写回；变量中的未知 legacy 扩展字段继续保留。分组名称在各自作用域内按忽略大小写判重，避免编辑器归一化时静默合并内容。
- 新建函数图会自动创建唯一入口节点和一个返回节点。正常状态下入口节点不可删除、剪切或复制；载入缺少入口的异常旧文件时，详情面板只显示一次性的“恢复入口节点”。
- 函数图必须至少保留一个返回节点，也可以为不同分支添加多个返回节点。所有返回节点共享并自动同步同一套输出参数签名；保存或运行前必须保证每条可结束的执行路径到达其中一个返回节点。
- 函数文件应有稳定 `functionId` 和签名；修改已上线函数参数顺序或类型属于兼容变更。
- 函数内发生 Yield 时，恢复后仍在原函数帧继续；函数返回后再回到调用者后续节点。

### 4.4 保存、自动保存与恢复边界

- 打开原生 `.obp/.obpf` 时会先校验原始 JSON，再做编辑器归一化；原始内容存在明确的核心致命错误，或恢复时确认丢失节点/连线时，原路径进入保护状态，只允许另存副本。显式“强制保存”会先原子写入同目录 `.bak` 备份，但不能绕过核心保存门禁。
- 手动保存、另存为、强制保存、保存全部和自动保存共用同一个门禁。`blocksSave=true` 的当前文档核心诊断始终阻止正式持久化；项目开启“保存前校验”后，普通核心 error 也会阻止保存，但 `flow.possible-cycle` 和带 `target` 的运行目标诊断仍不阻止保存。
- 保存被阻止时不会调用 `SaveGraph/ForceSaveGraph`，不会改动原文件或 `.bak`，标签继续保持 dirty；桌面端会在应用配置目录的 `recovery/` 下原子写入恢复快照。同一源文件或未命名标签最多保留最新 5 份，超过 30 天自动清理。
- 启动时发现恢复快照会提供“恢复、保留、删除”。恢复内容进入受保护的 dirty 标签，不会直接运行或覆盖原路径；修复致命问题后应另存为新文件。正式保存成功后清理对应恢复快照。
- 项目设置中的自动保存仅在桌面端生效，支持关闭、1 分钟、3 分钟和 5 分钟。它只覆盖已有路径、已修改、不存在核心保存阻断且不存在兼容性损失的标签；无路径、正在保存、需要转存原生格式或受保护的标签会被跳过。
- 图文件、项目设置和应用配置均使用同目录临时文件加原子替换，避免进程中断留下半份 JSON。最近文件记录失败只记录诊断，不会把已经成功的图保存报告成失败。
- `.vgf` 迁移会在 `legacy` 状态中保留未知根字段、节点字段和边字段；导回 legacy 时仅向身份仍匹配的原节点/原边恢复这些扩展，当前编辑器维护的已知字段优先。
- legacy `.vgf` 无法表达实例变量。只要图中存在 scope=`instance` 的变量，编辑器会要求保存为原生 `.obp`，Go 导出层也会拒绝 `.vgf` 导出，避免静默降级为局部变量。
- Undo/Redo 保留最近 100 个完整编辑事务。文本连续输入在失焦时提交为一次事务，布尔值、数组项和动态分支增删也可撤销。
- 桌面校验还会走与运行时相同的 Go 编译器规则。校验沙箱只加载当前图实际引用的 workspace 函数及其传递依赖，无关目录中的函数错误不会污染当前图；被直接或间接引用的函数仍按真实引擎规则编译。原生文档中带 `legacyClass + legacyInputs/legacyOutputs` 的兼容节点，在外部节点 schema 缺失时会用文档内嵌端口生成仅供本次校验的 fallback definition；真实 `nodes/*.json` 始终优先。该 fallback 只能证明文档结构可以编译，不能代替生产宿主注册同名 Go 工厂。Go 诊断标记为 `target.go`，可以设置 `blocksRun`，但不能设置 `blocksSave`；未来其他语言目标遵循相同边界。浏览器模式没有 Go engine，只能返回结构解析结果并报告 `engine.unavailable` 警告，不能作为上线前编译验证。
- 原生 `.obp` 的自定义节点实例会内嵌一份端口清单（`legacyInputs/legacyOutputs`），运行时引擎只认这份清单。`nodes/*.json` 给自定义节点新增端口后，既有蓝图里的旧实例再次保存时，编辑器会把这份清单与当前节点定义对齐：补上新端口（文件里已有端口沿用原 label/type，定义中已移除的旧端口保留在清单末尾），无需手工修改蓝图文件。旧实例打开后直接显示新端口，可连线、可保存；只改节点定义而不重新保存图，不会改动已有蓝图文件。

### 4.5 蓝图合法性与逻辑检查

核心分析器只依赖 `GraphDocument`、端口 schema 和语言无关控制流语义，不依赖 Go 节点工厂。可达性、数据活性和强连通分量分析均使用迭代遍历，深图不会因递归调用栈溢出；一次检查会返回全部已确认问题，而不是只返回第一个错误。

- `flow.unreachable-node`：带执行语义的节点无法从任何入口到达。默认允许保存，开启“保存前校验”后阻止保存。
- `flow.unused-data-node`：纯数据节点或数据岛没有被任何可达执行路径消费。它是警告，不阻止保存。
- `connection.multiple-producers`：同一数据输入有多个生产者；`flow.exec-fanout`：同一普通 Exec 输出直接连接多个目标。两者都属于确定的核心结构错误并阻止保存和运行。
- `flow.data-cycle`：数据依赖图存在自环或多节点强连通分量；`flow.exec-cycle`：规范化结构化循环后仍存在 Exec 自环或强连通分量。每条诊断携带完整、稳定排序的 `nodeIds`，并阻止保存和运行。
- 内建 ForLoop、While 和已证明来源位于对应循环体内部的 ForLoopBreak 不会被误报为非结构化死循环。来自循环体外部或绕过循环体的 break 回边仍按 `flow.exec-cycle` 处理。
- 未知或 opaque legacy 节点缺少可靠控制流语义时只报告 `flow.possible-cycle`。该诊断即使在严格保存模式下也不阻止保存，避免未来语言扩展或旧文件内容被误杀。
- 缺少入口、跨入口数据连接等普通逻辑问题继续显示在问题面板中；是否在严格模式下阻止保存由结构化诊断字段决定，不解析本地化错误文案。

## 5. 节点 JSON 字段说明

编辑器能读取两种 schema。外部 Go 业务节点推荐使用 legacy runtime schema，因为它能用 `name + port_id` 直接与 `IExecNode.GetName()` 绑定。Native schema 更适合编辑器内建类型；任意新 `id` 不会自动获得 Go 执行实现。

### 5.1 Runtime schema：节点字段

```json
{
  "name": "QueryRoleLevel",
  "title": "查询角色等级",
  "title_en": "Query Role Level",
  "package": "角色",
  "package_en": "Role",
  "description": "读取角色当前等级",
  "description_en": "Read current role level",
  "is_pure": false,
  "width": 280,
  "inputs": [],
  "outputs": []
}
```

| 字段 | 必填 | 说明 |
| --- | --- | --- |
| `name` | 是 | 运行时内部名称，必须与 Go `GetName()` 一致；入口节点可带 `_数字ID` 后缀 |
| `title/title_en` | 建议 | 中英文显示标题 |
| `package/package_en` | 建议 | 节点库分类 |
| `description/description_en` | 否 | 节点副标题和用途 |
| `is_pure` | 否 | 兼容字段；实际行为以端口和 Go 实现为准 |
| `width` | 否 | 节点显示宽度 |
| `inputs/outputs` | 是 | 输入、输出端口数组 |

### 5.2 Runtime schema：端口字段

```json
{
  "name": "角色ID",
  "name_en": "Role ID",
  "type": "data",
  "data_type": "Integer",
  "has_input": true,
  "default_value": 0,
  "hide_icon": false,
  "port_id": 1
}
```

| 字段 | 说明 |
| --- | --- |
| `name/name_en` | 端口显示名称 |
| `type` | `exec`、`callback` 或 `data`；`callback` 只能作为异步回调源连接普通 `exec` 输入 |
| `data_type` | `Integer`、`Float`、`Boolean`、`String`、`Array`、`Any`；`TimerHandle` 仅用于读取旧文件，新 Timer 不再公开句柄 |
| `has_input` | 输入数据口是否显示默认值控件 |
| `default_value` | 默认输入值 |
| `tip` | 输入口悬停提示（编辑器内可编辑，全局生效） |
| `pin_widget` | 数组控件可用 `IntegerArrayWdg`、`StringArrayWdg` |
| `hide_icon` | 是否隐藏端口图标 |
| `port_id` | 稳定的端口下标；输入和输出分别从 0 编号，发布后禁止重排 |

端口总数上限为 4096，`port_id` 最大为 4095；同一输入数组或输出数组中禁止重复 `port_id`。

### 5.3 Native editor schema

```json
{
  "id": "origin.example.score-branch",
  "sourceName": "ScoreBranch",
  "title": "评分分支",
  "titleEn": "Score Branch",
  "category": "示例",
  "categoryEn": "Examples",
  "kind": "flow",
  "subtitle": "按评分选择出口",
  "width": 300,
  "inputs": [
    { "key": "exec", "label": "", "type": "exec" },
    { "key": "score", "label": "评分", "type": "data", "data_type": "Integer", "defaultValue": 0 }
  ],
  "outputs": [
    { "key": "low", "label": "低", "type": "exec" },
    { "key": "high", "label": "高", "type": "exec" }
  ]
}
```

| 字段 | 说明 |
| --- | --- |
| `id` | GraphDocument 中稳定的 `typeId` |
| `sourceName` | 原始运行时名称或入口来源名 |
| `title/category/subtitle` | 标题、节点库分类、副标题；带 `En` 后缀的是英文 |
| `kind` | `event`、`flow`、`function`、`variable`；通常可由端口推断 |
| `inputs/outputs` | 使用稳定字符串 `key` 的端口 |
| `defaultValue` | Native schema 的输入默认值，注意是 camelCase |
| `arrayItemType` | 数组项控件类型：`number` 或 `string` |
| `dynamicOutputs` | Sequence 一类动态输出开关 |
| `dynamicBranch` | 动态参数与动态分支出口的映射配置 |

重要：Native schema 能显示不等于 Go engine 能执行。只有当前 document 映射认识该 `id`，或导出文档携带可执行的 legacy class/端口信息，并且 Go 注册了工厂时，才具备执行能力。

## 6. 新建各种节点

### 6.1 纯数据节点

纯数据节点没有 Exec 端口，按下游读取需求求值。Go `Exec` 设置数据输出后返回 `-1, nil`。

```json
{
  "name": "AddBusinessScore",
  "title": "业务评分相加",
  "package": "业务运算",
  "is_pure": true,
  "inputs": [
    { "name": "A", "type": "data", "data_type": "Integer", "has_input": true, "default_value": 0, "port_id": 0 },
    { "name": "B", "type": "data", "data_type": "Integer", "has_input": true, "default_value": 0, "port_id": 1 }
  ],
  "outputs": [
    { "name": "结果", "type": "data", "data_type": "Integer", "port_id": 0 }
  ]
}
```

适合无副作用计算。禁止在纯节点中发 RPC、写数据库或修改宿主状态，因为下游可能多次重新求值。

### 6.2 同步执行节点

```json
{
  "name": "GrantReward",
  "title": "发放奖励",
  "package": "奖励",
  "inputs": [
    { "name": "", "type": "exec", "port_id": 0 },
    { "name": "奖励ID", "type": "data", "data_type": "Integer", "has_input": true, "default_value": 0, "port_id": 1 }
  ],
  "outputs": [
    { "name": "完成", "type": "exec", "port_id": 0 },
    { "name": "数量", "type": "data", "data_type": "Integer", "port_id": 1 }
  ]
}
```

同步完成后 `Exec()` 返回 `0, nil`，表示从输出 Exec 端口 0 继续。

### 6.3 多分支节点

```json
{
  "name": "CheckPermission",
  "title": "检查权限",
  "package": "权限",
  "inputs": [
    { "name": "", "type": "exec", "port_id": 0 },
    { "name": "用户ID", "type": "data", "data_type": "Integer", "port_id": 1 }
  ],
  "outputs": [
    { "name": "无权限", "type": "exec", "port_id": 0 },
    { "name": "有权限", "type": "exec", "port_id": 1 },
    { "name": "权限等级", "type": "data", "data_type": "Integer", "port_id": 2 }
  ]
}
```

`Exec()` 返回 0 或 1 选择对应 Exec 输出。异步节点如果有多个出口，使用 `ResumeTo(0, ...)` 或 `ResumeTo(1, ...)`。

### 6.4 入口节点

入口 runtime `name` 最后一个下划线后的十进制数字是入口 ID：

```json
{
  "name": "Entrance_BattleTurn_000101",
  "title": "战斗回合入口",
  "package": "入口",
  "inputs": [],
  "outputs": [
    { "name": "", "type": "exec", "port_id": 0 },
    { "name": "战斗ID", "type": "data", "data_type": "Integer", "port_id": 1 },
    { "name": "回合数", "type": "data", "data_type": "Integer", "port_id": 2 }
  ]
}
```

Go 工厂的 `GetName()` 返回去掉数字后缀的 `Entrance_BattleTurn`；调用时使用入口 ID `101`，参数按数据输出端口顺序传入。入口 ID 在同一图内必须唯一。

### 6.5 数组和 Any 节点

Go 数组类型为 `PortArray []ArrayData`。整数数组示例：

```go
items := bp.PortArray{
    {IntVal: 10},
    {IntVal: 20},
}
```

`Any` 可承载任意值，但会降低编辑器类型校验能力。跨文件持久化的值应优先使用明确类型；不要把不可序列化、带锁或拥有外部生命周期的 Go 对象写入蓝图持久数据。

当前 `Array` 保持兼容优先的扁平动态数组语义：旧蓝图可以继续混合写入数字、布尔值和字符串，混合类型本身不阻止保存。运行时在 `Port` 内部记录新解析元素的实际标量类型，不改变 `ArrayData`、`.obp` 或 `.vgf` 格式；`GetArrayInt`、`GetArrayString`、`ForeachIntArray` 等类型明确的节点读取到不兼容元素时返回执行错误，不做截断或用零值冒充成功。数字字符串继续兼容 Integer 与 String 两种读取，宿主直接构造且无法判定零值类型的旧 `PortArray` 继续使用原有字段语义。对象、嵌套数组、`null` 等当前不支持的数组元素会产生明确的校验/编译错误，不再被静默丢弃；该错误阻止执行，但不阻止保存，以便修复和兼容导入内容。

整数端口和整数变量默认值支持完整的 Go `int64` 范围。为兼容旧文件和 JavaScript：`Number` 可精确表示的整数继续保存为 JSON number，新输入或编辑的超安全范围整数在 `.obp/.obpf` 中保存为十进制字符串；读取旧文件中未加引号的超安全范围整数时，编辑器使用内部精确整数标记保留原始十进制文本及 JSON number 类型。已知 Integer 控件会把该标记转换为可编辑的十进制字符串，拒绝输入小数、指数形式和超出 int64 范围的内容；旧文件中已有的非法值会保留并用红框标识，只有用户提交合法整数后才更新，避免打开文件即静默改写。未知 legacy 字段和 `Any` 数据在打开、撤销及保存后仍输出原数值 token，不会被转成字符串或经过 JavaScript `Number` 丢失精度。Go 校验器和编译器同时接受 number 与十进制字符串两种 Integer 表示，导出 `.vgf` 时恢复为旧格式的 JSON 数字。旧编辑器保存的节点 Integer 空字符串继续按 `0` 读取并在编辑时归一化；Integer 变量的空字符串仍是严重错误。小数和超出 int64 范围的值也属于严重默认值错误。`itemType` 元数据和嵌套数组暂不写入现有文件格式，待类型契约稳定后再以可选字段设计，缺省值必须继续表示 legacy 任意项。

### 6.6 动态 Sequence 和动态分支

- `dynamicOutputs: true` 用于 Sequence 一类可增加执行出口的节点。
- `dynamicBranch.controlInput` 指向承载分支值的数组输入 key。
- `defaultOutput` 是不随分支增减的默认出口。
- `outputPrefix/outputStartIndex` 定义动态出口 key。
- `maxBranches` 必须与 Go 编译器支持上限一致。
- `hiddenOutputKeys` 只用于保留旧端口编号占位。

动态输出端口上限为 256。修改动态端口规则时必须同时验证编辑器保存、GraphDocument 转换和 Go 编译。

### 6.7 异步节点

异步节点的 JSON 与普通多分支节点相同，区别在 Go `Exec()` 内调用 `Yield`。只要需要通过 `Resume/ResumeTo` 写数据，就必须把所有 Exec 输出放在输出数组前部，并让数据输出连续排列在后部；恢复参数从第一个数据输出开始逐项写入。完整示例见第 10 节。

## 7. 蓝图、函数、循环和返回语义

### 7.1 循环内异步恢复

当前 VM 会保存循环帧。循环体内节点挂起时，恢复后：

1. 从异步节点选定的 Exec 输出继续。
2. 执行当前循环体余下节点。
3. 当前迭代结束后进入下一迭代。

不会重新执行当前异步节点，也不会额外增加一次循环。比如挂起时 `i=1`，恢复并完成当前循环体后，下一轮是 `i=2`。

### 7.2 函数内异步恢复

函数调用使用 VM CallStack。函数内 Yield 不会丢失调用者：恢复后完成函数，函数返回值映射回调用节点，然后调用者继续后续执行流。

### 7.3 返回结果

`PortArray` 是顶层 Execution 的返回集合。函数返回节点负责函数输出，不等同于顶层 `Append*Return`。业务调用方应为每个入口定义稳定的返回契约，例如：

```text
入口 101：returns[0]=技能ID(Integer)，returns[1]=目标ID(Integer)
```

上线后不要随意改变返回顺序或类型。

## 8. Go 节点实现与注册

### 8.1 IExecNode

```go
type IExecNode interface {
    GetName() string
    Exec() (int, error)
}
```

推荐嵌入 `BaseExecNode` 获取端口和宿主模块访问方法。

### 8.2 纯数据节点实现

```go
type AddBusinessScoreNode struct {
    bp.BaseExecNode
}

func (*AddBusinessScoreNode) GetName() string { return "AddBusinessScore" }

func (n *AddBusinessScoreNode) Exec() (int, error) {
    a, ok := n.GetInPortInt(0)
    if !ok {
        return -1, fmt.Errorf("input 0 is not Integer")
    }
    b, ok := n.GetInPortInt(1)
    if !ok {
        return -1, fmt.Errorf("input 1 is not Integer")
    }
    if !n.SetOutPortInt(0, a+b) {
        return -1, fmt.Errorf("set output 0 failed")
    }
    return -1, nil
}
```

### 8.3 同步流程节点实现

```go
type RewardService interface {
    Grant(rewardID int64) (count int64, err error)
}

type GrantRewardNode struct {
    bp.BaseExecNode
    rewards RewardService
}

func (*GrantRewardNode) GetName() string { return "GrantReward" }

func (n *GrantRewardNode) Exec() (int, error) {
    rewardID, ok := n.GetInPortInt(1)
    if !ok {
        return -1, fmt.Errorf("rewardID is not Integer")
    }
    count, err := n.rewards.Grant(rewardID)
    if err != nil {
        return -1, err
    }
    if !n.SetOutPortInt(1, count) {
        return -1, fmt.Errorf("set count failed")
    }
    return 0, nil
}
```

### 8.4 通过工厂注入依赖

`NodeDefinition.New` 会为每次节点执行创建新对象。工厂必须返回新节点，不能返回共享可变实例：

```go
engine.RegisterExecNode(func() bp.IExecNode {
    return &GrantRewardNode{rewards: rewardService}
})
```

如果节点需要宿主模块，也可通过 `GetBlueprintModule()` 取出 `IBlueprintModule` 并做明确类型断言。优先注入小接口，减少节点对完整服务对象的依赖。

### 8.5 注册顺序

自定义工厂必须在 `Init` 前注册：

```go
engine := &bp.Blueprint{}
engine.RegisterExecNode(func() bp.IExecNode { return &NodeA{} })
engine.RegisterExecNode(func() bp.IExecNode { return &NodeB{client: client} })
if err := engine.Init(nodeDir, graphDir, module, logger); err != nil {
    return err
}
```

`GetName()`、JSON `name` 去掉入口 ID 后缀后的名称、Registry 名称三者必须一致，否则 `Init` 会报告节点尚未注册。

### 8.6 新增一个可执行节点的完整清单

1. 在宿主和编辑器都能读取的 `nodes/*.json` 中声明节点，先确定稳定的 `name`、输入输出顺序和 `port_id`。
2. 在编辑器选择“文件 → 刷新节点库”，把节点放入测试蓝图，连接所有必要的 Exec 和数据端口并保存。
3. 实现同名 `IExecNode`；同步节点设置输出并返回 Exec 出口，异步节点遵循第 10 节的 Yield 契约。
4. 使用返回新对象的工厂调用 `RegisterExecNode`，并且必须早于 `Init`。
5. `Init` 加载与编译节点定义和蓝图；任何“能显示但未注册”“端口类型不匹配”“入口冲突”都应在这一阶段阻止启动。
6. 至少测试默认值、边界值、随机输入和错误路径；异步节点还要测试成功、失败、超时、取消、重复回调和 Dispatcher 拒绝。
7. 发布后把节点 `name`、入口 ID、端口编号、参数顺序和返回顺序视为兼容契约；需要变更时新增版本化节点，不直接重排旧端口。

## 9. Go 图加载与执行场景

### 9.1 Do：普通阻塞调用

`Do` 使用后台 Context，并等待 Execution 完成。适合同步图，或允许当前 goroutine 等待的异步图：

```go
returns, err := engine.Do(graphID, entranceID, args...)
```

### 9.2 DoContext：超时和取消

```go
ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
defer cancel()

returns, err := engine.DoContext(ctx, graphID, entranceID, args...)
```

必须传入非 nil Context。Context 取消后，Execution 终止；外部 RPC 或定时器资源是否取消仍由业务节点或宿主管理。

### 9.3 Start：事件循环和异步图

`Start` 返回 `Execution`，不阻塞等待完成：

```go
execution, err := engine.Start(ctx, graphID, entranceID, args...)
if err != nil {
    return err
}

go func() {
    <-execution.Done()
    returns, runErr := execution.Result()
    consumeResult(returns, runErr)
}()
```

事件循环、Actor、GUI 线程和单线程服务器中，可能 Yield 的图必须用 `Start`。如果在事件循环中调用 `Do/DoContext` 阻塞，而恢复任务又需要投递回同一事件循环，会造成死锁。

### 9.4 Execution 接口

| 接口 | 说明 |
| --- | --- |
| `ID()` | 本次执行 ID |
| `Done()` | 终态关闭的 channel |
| `State()` | Pending/Running/Suspended/Completed/Canceled/Failed |
| `IsDone()` | 是否已经进入终态 |
| `Result()` | 完成前返回 `ErrExecutionPending`；完成后返回结果副本和错误 |
| `Cancel()` | 请求取消；已经终态时返回 false |

### 9.5 Dispatcher 选择

| Dispatcher | 初始执行 | Yield 恢复 | 适用场景 |
| --- | --- | --- | --- |
| 默认 worker | worker 队列 | worker 队列 | 无线程归属要求的通用服务 |
| `NewInlineExecutionDispatcher` | 调用方立即执行 | 调用 Resume 的 goroutine 立即执行 | 纯同步、测试、明确允许回调线程继续执行 |
| `NewActorExecutionDispatcher(enqueue)` | 当前调用线程立即执行 | `enqueue` 指定的事件队列 | Actor、GUI、游戏主循环、任意线程归属宿主 |
| 自定义 `ExecutionDispatcher` | 由实现决定 | 由实现决定 | 自定义 executor、协程调度器、优先级队列 |

设置必须发生在启动 Execution 前：

```go
engine.SetExecutionDispatcher(dispatcher)
```

### 9.6 实例和关闭

- `Create` 返回 0 表示图不存在或 Blueprint 已关闭。
- `ReleaseGraph` 会释放实例并取消该实例仍未完成的 Execution。
- `Close` 会关闭 Blueprint、释放所有实例并取消全部 Execution；重复调用安全。
- `HotReload` 编译成功后原子替换只读图池；失败时保留旧图和加载配置。
- 已经开始或挂起的 Execution 继续使用启动时捕获的旧编译图和局部变量；之后的 `Start/Do` 获取新图并从新默认值初始化。
- 热加载时，实例变量按稳定变量 ID 和数据类型复用当前值，重命名不会丢值；新增变量从新默认值初始化，类型变化创建新类型槽。旧槽保留到实例释放，使已经挂起的旧 Execution 仍可安全完成。局部变量不跨 Execution 迁移。删除图后旧 Execution 可完成，但该 `graphID` 的新调用返回 `ErrGraphNotFound`。
- `Init` 只用于没有实例和活动 Execution 的完整初始化；运行中重复调用返回 `ErrBlueprintInUse`。无实例时重复 Init 会整体替换图池，加载失败不改变当前 module、logger、路径和图池。

## 10. 通用异步节点

### 10.1 原理

```mermaid
flowchart LR
    A["Exec 复制输入"] --> B["Yield(exec 输出)"]
    B --> C["发起 RPC/Timer"]
    C --> D["返回 ErrExecutionSuspended"]
    D --> E["外部 callback"]
    E --> F["Resume 或 ResumeTo"]
    F --> G["ExecutionDispatcher"]
    G --> H["恢复原 VM 上下文"]
```

`Yield` 是 `Exec()` 的终止边界。恢复不会回到 Go 函数中 `Yield()` 后面的下一行，而是从蓝图中选定的 Exec 输出继续。

强制契约：

1. `Yield` 成功后立即返回 `-1, ErrExecutionSuspended`。
2. 未创建 Yield 时禁止返回 `ErrExecutionSuspended`。
3. `Yield(nextPort)` 的 `nextPort` 必须是 Exec 输出端口下标。
4. 一个 handle 只能成功恢复一次。
5. `Resume` 使用 Yield 时指定的出口；`ResumeTo` 可以选择另一个 Exec 出口。
6. 恢复参数从第一个数据输出端口开始，按输出端口顺序写入。
7. callback 不得访问 `BaseExecNode`、输入端口或输出端口。

`Resume/ResumeTo` 返回 nil 只表示恢复任务已被 Dispatcher 接受，不表示后续蓝图已经执行完成。恢复参数数量或类型错误、后续节点失败等错误会使 Execution 进入 Failed，宿主仍须通过 `Done + Result` 取得最终结果。

下列示例中的 `reportAsyncError`、`retryLater` 是宿主应用需要提供的错误上报与延迟重试函数，不属于 OriginBlueprint API。

### 10.2 定时器到期后恢复

```go
type TimerProvider interface {
    After(delay time.Duration, callback func()) (cancel func())
}

type WaitForTimerNode struct {
    bp.BaseExecNode
    timers TimerProvider
}

func (*WaitForTimerNode) GetName() string { return "WaitForTimer" }

func (n *WaitForTimerNode) Exec() (int, error) {
    delayMs, ok := n.GetInPortInt(1)
    if !ok || delayMs < 0 {
        return -1, fmt.Errorf("invalid delayMs %d", delayMs)
    }
    value, ok := n.GetInPortInt(2)
    if !ok {
        return -1, fmt.Errorf("value is not Integer")
    }

    // 从这里开始只把普通值和 handle 交给 callback。
    handle, err := n.Yield(0)
    if err != nil {
        return -1, err
    }
    n.timers.After(time.Duration(delayMs)*time.Millisecond, func() {
        if resumeErr := handle.Resume(value); resumeErr != nil {
            reportAsyncError(resumeErr)
        }
    })
    return -1, bp.ErrExecutionSuspended
}
```

对应输出建议为：`completed(exec, port_id=0)`、`value(Integer, port_id=1)`。`Resume(value)` 写入数据输出 1，然后从 Exec 输出 0 继续。

Core 取消 Execution 时不会自动取消业务 TimerProvider 的底层任务。若计时任务开销较大，宿主必须建立自己的 request/execution 到 timer cancel 的映射；即使未取消，timer 到期后的 `Resume` 也会返回取消或释放错误，不能忽略该错误。

### 10.3 RPC 成功和失败分支

节点输出顺序：

```text
0 succeeded    exec
1 failed       exec
2 value        Integer
3 errorCode    Integer
4 errorMessage String
```

```go
type RPCResponse struct {
    Value int64
}

type AsyncRPC interface {
    Call(requestID int64, callback func(RPCResponse, error))
}

type CallRPCNode struct {
    bp.BaseExecNode
    client AsyncRPC
}

func (*CallRPCNode) GetName() string { return "CallRPC" }

func (n *CallRPCNode) Exec() (int, error) {
    requestID, ok := n.GetInPortInt(1)
    if !ok {
        return -1, fmt.Errorf("requestID is not Integer")
    }
    handle, err := n.Yield(0)
    if err != nil {
        return -1, err
    }

    n.client.Call(requestID, func(response RPCResponse, callErr error) {
        if callErr != nil {
            // 三个参数依次写 value、errorCode、errorMessage。
            if err := handle.ResumeTo(1, int64(0), int64(503), callErr.Error()); err != nil {
                reportAsyncError(err)
            }
            return
        }
        if err := handle.ResumeTo(0, response.Value, int64(0), ""); err != nil {
            reportAsyncError(err)
        }
    })
    return -1, bp.ErrExecutionSuspended
}
```

不要在 callback 中调用 `n.SetOutPort*`。挂起 Context 由 VM 保留，只有 `Resume/ResumeTo` 可以安全写入恢复输出并继续执行。

### 10.4 Dispatcher 提交失败

`Resume/ResumeTo` 可能返回：Execution 已取消、实例已释放、Blueprint 已关闭、handle 已使用、目标端口非法或 Dispatcher 拒绝任务。Dispatcher 拒绝提交时 handle 会恢复为可重试状态；是否重试、退避或记录告警由宿主策略决定。其他错误通常不应重试。

```go
err := handle.Resume(value)
switch {
case err == nil:
case errors.Is(err, bp.ErrExecutionRejected):
    retryLater(func() {
        if retryErr := handle.Resume(value); retryErr != nil {
            reportAsyncError(retryErr)
        }
    })
case errors.Is(err, bp.ErrExecutionCanceled),
     errors.Is(err, bp.ErrGraphReleased),
     errors.Is(err, bp.ErrBlueprintClosed):
    // 生命周期已经结束，只清理外部资源。
default:
    reportAsyncError(err)
}
```

重试时必须保证同一时刻只有一个重试者持有该 handle。

### 10.5 内置 Delay 与回调定时器

`Delay` 和 `Create Timer` 的异步语义不同：

| 节点 | 当前 Execution | 到期行为 | 可按 Key 清除 |
| --- | --- | --- | --- |
| `Delay` | 仅挂起当前这一次 Execution | 恢复同一 VM、Context、循环和函数栈 | 否，可用 `Execution.Cancel` 取消整次执行 |
| `Create Timer` | 不挂起；从 `Created` 立即继续并结束原流程 | 从 `On Triggered` 目标创建新的独立 Execution | 是，使用 `Clear Timer` 和静态 Timer Key |

同一蓝图实例可以同时存在多个挂起的 `Delay`；同一个入口被多次触发时，每次都有自己的 VM 和恢复句柄，不会阻塞整个蓝图，也不会覆盖前一次延迟。

`Create Timer` 输入为 `Exec`、`Duration(ms)`、`Looping`、`Timer Key`，输出为普通执行出口 `Created` 和黄色实线箭头回调出口 `On Triggered`（回调连线为黄色虚线）。`Created` 在创建成功后立即执行；`On Triggered` 首次和后续都等待一个 `Duration`。循环 Timer 要求 `Duration>0`，并在上一次回调 Execution 完成后再等待一个 `Duration`，不会重叠执行同一个循环 Timer 的回调。

Timer Key 是图内静态字面量：

- 同一文档中的两个 `Create Timer` 不允许使用同一个 Key，编辑器校验和编译都会报错。
- Key 输入不能连接数据线；`Clear Timer` 直接填写要停止的 Key。
- 同一 `GraphInstance` 中，一个尚未触发或清除的 Key 不能再次创建，动态重复进入会返回 `ErrTimerKeyAlreadyExists`。
- 不同 `GraphInstance` 的同名 Key 相互隔离。
- 一次性 Timer 在开始回调前释放 Key；`Clear Timer` 会取消等待中的任务。若循环 Timer 的回调已经开始，Clear 允许当前回调完成，但阻止下一轮。

`On Triggered` 不是普通同步出口。创建 Timer 时，运行时会为它保存独立的捕获帧；触发后把捕获帧恢复到新的 Execution，再沿回调分支执行。因此编辑器允许回调分支像普通蓝图一样连接并读取创建点之前的输出，但语义是“创建时快照”：

- 已经产生的节点输出和 execution-scope 局部变量取创建 Timer 时的值。
- `Created` 后续流程再修改的局部值，不会反向改变已保存的捕获帧。
- 每个 Timer 各有一份深复制快照，多入口、多 Timer 不会互相覆盖。
- 尚未求值的纯数据节点会在回调 Execution 中求值；此时读取 instance-scope 变量可取得触发时的当前值。若该值在创建前已经被上游流程物化，则使用捕获的快照。
- `On Triggered` 本身不需要额外“回调参数输出”；跨异步边界需要的值由编译连接和捕获帧提供。

`ReleaseGraph` 和 `Close` 会取消实例中所有尚未触发的内置 Delay/Timer 任务。可用 `SetTimerScheduler(TimerScheduler)` 将系统 `time.AfterFunc` 替换成服务器自己的调度轮或测试时钟。

## 11. 特殊宿主和恢复场景

### 11.1 通用事件循环/Actor 适配

`NewActorExecutionDispatcher` 的名字强调 Actor 场景，但参数只是通用 `enqueue func(func())`。任何要求线程归属的事件循环都可使用：

```go
engine.SetExecutionDispatcher(
    bp.NewActorExecutionDispatcher(host.Enqueue),
)
```

其语义是：

- `Start` 的初始执行在当前宿主线程立即开始。
- Yield 后的恢复统一通过 `host.Enqueue` 投递。
- Core 不知道 Actor、service 或 GUI 的具体类型。

事件循环中的完整调用方式：

```go
func (h *Host) RunBlueprint(graphID, entranceID int64, args ...any) error {
    execution, err := h.blueprint.Start(h.ctx, graphID, entranceID, args...)
    if err != nil {
        return err
    }
    go func() {
        <-execution.Done()
        h.Enqueue(func() {
            returns, runErr := execution.Result()
            h.OnBlueprintResult(returns, runErr)
        })
    }()
    return nil
}
```

等待 `Done()` 的 goroutine 只负责把最终处理投递回宿主，不直接修改宿主线程专属状态。

### 11.2 多个异步 Execution

每次 `Start` 都有独立 VM 和 Yield token，可以同时挂起。RPC callback 必须保存各自的 handle，禁止用“节点 ID -> 单个全局 handle”覆盖前一次请求。

### 11.3 取消和回调竞态

- `Cancel` 与 callback 可能并发；以 `Resume` 返回值为准。
- 取消后 callback 仍可能到达，必须容忍取消错误并释放外部资源。
- `ReleaseGraph` 和 `Close` 同样会使后续 Resume 失败。
- 自定义节点若持有共享 client/cache/map，需要自行同步；不要把它放到共享 `ExecNode`。

### 11.4 循环、Sequence 和函数

恢复继续使用原 VM，不重建流程上下文：

- Sequence：恢复分支完成后才进入后续兄弟分支。
- 循环：完成当前迭代余下流程，再进入下一迭代。
- break：恢复后命中 break 时结束循环，再执行 completed。
- 函数：恢复函数帧，函数返回后继续 caller。

## 12. 其他 Go 接口

### 12.1 手工 Registry 和 CompileGraph

不使用目录加载时，可手工构图：

```go
registry := bp.NewRegistry()
registry.Register(bp.NewNodeDefinition(
    "Entrance_IntParam",
    func() bp.IExecNode { return &bp.EntranceIntParam{} },
    nil,
    []bp.IPort{bp.NewPortExec()},
))
registry.Register(bp.NewNodeDefinition(
    "MyNode",
    func() bp.IExecNode { return &MyNode{} },
    []bp.IPort{bp.NewPortExec(), bp.NewPortInt()},
    []bp.IPort{bp.NewPortExec(), bp.NewPortInt()},
))

config := bp.GraphConfig{
    Nodes: []bp.NodeConfig{
        {ID: "entry", Class: "Entrance_IntParam_100"},
        {ID: "work", Class: "MyNode"},
    },
    Edges: []bp.EdgeConfig{
        {SourceNodeID: "entry", SourcePortID: 0, DesNodeID: "work", DesPortID: 0},
    },
}
compiled, err := bp.CompileGraph(registry, config)
if err != nil {
    return err
}
engine.AddCompiledGraph("manual", compiled)
```

手工 Registry 使用者必须自行注册入口定义、系统节点和业务节点。一般业务优先使用 `Blueprint.Init`，避免遗漏文件格式、函数别名和冲突检查。

### 12.2 低层 Graph.Do

```go
returns, err := bp.NewGraph(compiled).Do(entranceID, args...)
```

它不建立完整 Execution 生命周期，只适合同步测试或低层工具。图中任何节点可能 Yield 时禁止使用；生产并发调用优先经过 `Blueprint.Start/Do/DoContext`。

### 12.3 Trace

```go
type TraceLogger struct{}

func (*TraceLogger) TraceBlueprintNode(event bp.BlueprintTraceEvent) {
    log.Printf("step=%d graph=%s node=%s err=%s",
        event.Step, event.GraphName, event.NodeName, event.Error)
}

engine.SetTraceLogger(&TraceLogger{})
engine.SetTraceEnabled(true)
```

Trace 默认关闭；开启后会复制端口值，有额外开销。生产环境只在诊断窗口开启，并注意日志中的业务数据和隐私。

### 12.4 IBlueprintModule 和旧 logger

`IBlueprintModule` 只有 `TriggerEvent`，用于业务事件桥接和让节点通过 `GetBlueprintModule()` 访问宿主。`IBlueprintLogger` 是兼容类型；若实现 `BlueprintTraceLogger`，传给 `Init` 后可配合 Trace 使用。

### 12.5 DiagnosticSink 与结构化错误

同步调用始终检查返回的 `error`。异步调用除等待 `Execution.Done()` 并读取 `Result()` 外，还可以配置可选的终态错误接收器：

```go
type DiagnosticSink struct{}

func (*DiagnosticSink) ReportBlueprintError(event bp.BlueprintError) {
    log.Printf("stage=%s graph=%s graphID=%d entranceID=%d executionID=%d node=%s pc=%d err=%v",
        event.Stage, event.GraphName, event.GraphID, event.EntranceID,
        event.ExecutionID, event.NodeID, event.PC, event.Cause)
}

engine.SetDiagnosticSink(&DiagnosticSink{})
```

`DiagnosticSink` 只接收 `ExecutionFailed`，正常完成、挂起和主动取消不会输出失败事件。未配置时不构造诊断日志；错误对象只在失败分支创建，不影响正常执行热路径。回调仅用于记录或上报，不要在回调中再次阻塞执行所属事件循环。

## 13. 使用约束与禁止用法

### 13.1 必须遵守

- JSON `name` 与 Go `GetName()` 保持一致。
- 新版文档的执行字段采用严格解析；编辑器元数据允许保留，但未知根字段、节点 `values` key、重复变量 ID、缺少入口或不完整函数图会在 `Init` 阶段报错。函数图中确定可达的无返回终止路径也会在编译阶段报错；复杂动态分支和循环无法确定时由运行时 `FunctionReturn` 保护兜底。为兼容历史资源，完全空的旧版 `.vgf` 占位图允许加载，但在补充入口前不能执行，调用会返回 `ErrEntranceNotFound`。
- 工厂每次返回新的节点对象。
- 输入读取和输出设置检查成功状态。
- 发布后保持入口 ID、函数 ID、端口编号、参数顺序和返回顺序稳定。
- Yield 成功后立即返回 `ErrExecutionSuspended`。
- 自定义异步节点的 callback 只捕获 handle 和复制后的普通值；内置 Timer 由 Core 创建捕获帧。
- 所有 `Resume/ResumeTo` 错误都要处理。
- 事件循环宿主使用能恢复线程归属的 Dispatcher。
- 实例不用时 `ReleaseGraph`，进程/模块释放时 `Close`。

### 13.2 禁止用法与替代

| 禁止用法 | 风险 | 正确替代 |
| --- | --- | --- |
| `Exec()` 内 `time.Sleep` | 阻塞 worker/事件循环 | Yield 后由外部 timer callback Resume |
| `Exec()` 内同步等待 RPC/channel | 延迟、死锁、吞吐下降 | 异步 callback + YieldHandle |
| callback 中访问 `BaseExecNode` 或端口 | Context 生命周期和并发错误 | Exec 内复制输入，只保留 handle |
| 一个 handle 恢复两次 | 后续流程重复或 `ErrYieldResumed` | 每个请求独立一次性 handle |
| `ResumeTo` 传数据时忽略输出顺序 | 数据写入错误端口 | Exec 输出在前，数据输出连续并逐项传参 |
| Actor/GUI 中 `Do` 等待异步图 | 恢复任务无法被事件循环处理 | `Start` 后让事件循环继续 |
| 任意 goroutine 直接修改宿主状态 | 数据竞争或线程归属破坏 | Dispatcher/Enqueue 回宿主 |
| 可能 Yield 的图使用 `Graph.Do` | 没有 Execution 生命周期 | `Blueprint.Start/DoContext` |
| 共享一个 `Graph` 并发执行 | VM/Context 状态冲突 | 通过并发安全的 `Blueprint` facade |
| 新业务使用旧 SetTimerByFunction/TimerHandle/Pause/Query 节点 | 已从节点库移除，只保留旧文件内容 | `Create Timer` + `On Triggered` + `Clear Timer` |
| 纯数据节点产生业务副作用 | 按需重算导致副作用重复 | 使用带 Exec 流的节点 |
| 改旧图端口编号只为调整显示 | 线上连线错位 | 保持 `port_id`，只改显示字段 |
| 未知旧节点直接删除 | 保存后线上信息丢失 | 保留 legacy hidden/fallback 信息 |

### 13.3 外部资源生命周期

Core 自动管理内置 Delay/Timer；自定义业务 RPC、Timer、订阅或数据库请求仍需业务节点明确：

- 如何取消底层请求。
- callback 晚到时如何清理。
- 图释放后是否仍持有大对象。
- Dispatcher 队列满时是否重试。
- 多次 callback 如何去重。

## 14. 进阶使用与性能

- 同一 `CompiledGraph` 可被多个实例和 Execution 共享，不要每次调用重新加载编译。
- 长期业务对象使用 `Create` 一次并复用 graphID；对象销毁时 `ReleaseGraph`。
- Trace 默认关闭。
- 不在节点热路径做反射、大量字符串 map 查找或重复 JSON 解析。
- 大数组和 Any 输出会被复制或保留到当前执行阶段，避免无界对象。
- 单次顶层执行共享 1,000,000 步预算；异步恢复不会重置预算。
- 函数调用深度受限制，禁止递归业务蓝图。
- 新节点端口总数、动态输出、函数签名都受 schema 上限约束，不要通过生成超大节点代替合理拆图。

推荐测试：

```powershell
go test ./engine/go/blueprint -count=1
go test -race ./engine/go/blueprint -count=1
```

修改节点 schema 或编辑器时：

```powershell
go test ./...
cd frontend
npm run test:layout
npm run build
```

## 15. 测试、排错和上线检查

### 15.1 自定义节点最小测试矩阵

- JSON 能加载，工厂名称匹配。
- 默认输入、数据连线和端口类型正确。
- 每个同步 Exec 出口均有覆盖。
- 纯节点在循环中重新求值正确且无副作用。
- 异步成功、失败、取消、重复 callback、Dispatcher 拒绝均有覆盖。
- 异步节点在 Sequence、循环和函数内恢复位置正确。
- race 测试通过。
- 蓝图返回值与独立 Go 参考逻辑对比。

### 15.2 常见问题

| 现象 | 优先检查 |
| --- | --- |
| 编辑器有节点，Init 报未注册 | JSON `name` 与 `GetName()`；是否在 Init 前 Register |
| 节点标题显示成英文 class | schema 是否加载；是否错误写入自定义 label |
| 连线打开后消失 | 端口 key/port_id 是否改变；fallback 端口是否完整 |
| Do 返回空数组 | 图是否经过 Append*Return；是否走到该执行分支 |
| Resume 后走错分支 | `ResumeTo` 的 Exec 输出下标 |
| Resume 数据错位 | 数据输出端口顺序和参数数量 |
| Actor 卡死 | 是否在 Actor 中阻塞调用可能挂起的 Do |
| 取消后仍收到 callback | 外部请求未取消；callback 应处理 Resume 取消错误 |
| 循环恢复后重复当前迭代 | 检查业务节点是否重复发 callback；VM 正常语义不会重跑当前节点 |
| 两次 Do 之间变量重置 | 这是普通变量的预期 Execution-local 语义；跨调用状态应放宿主或持久层 |
| 热加载后仍执行旧逻辑 | 已经开始/挂起的 Execution 固定使用旧版本；下一次 Start/Do 才使用新版本 |

### 15.3 上线前检查清单

- [ ] 新节点 JSON 和 Go 工厂均已部署。
- [ ] `name/GetName/port_id` 已冻结并记录。
- [ ] 入口参数和返回契约已与调用方核对。
- [ ] 新 Timer 使用静态唯一 Key，`On Triggered` 已连接，且已确认捕获值采用创建时快照语义。
- [ ] 异步节点没有阻塞等待，没有捕获节点 Context。
- [ ] 成功、失败、超时、取消和晚到 callback 已测试。
- [ ] 事件循环/Actor 使用 `Start`，Dispatcher 能投递回正确线程。
- [ ] 循环和函数内异步恢复已测试。
- [ ] 旧 `.vgf` 未丢失未知节点、边和端口编号。
- [ ] Go test、race、前端测试和构建通过。
- [ ] 用边界值和固定 seed 随机输入与 Go 参考实现做过对比。

自动对比结果见 `docs/BLUEPRINT_VERIFICATION_MATRIX_ZH.md`。

## 16. API 和错误索引

### 16.1 主要 API

| API | 用途 |
| --- | --- |
| `RegisterExecNode` | 注册业务节点工厂，必须在 Init 前 |
| `Init` | 加载节点定义和蓝图目录 |
| `AddCompiledGraph` | 手工加入编译图 |
| `Create` | 创建图实例；初始化显式实例变量，局部变量仍在每次 Start/Do 初始化 |
| `Start` | 非阻塞启动，异步和事件循环首选 |
| `Do/DoContext` | 阻塞等待最终结果 |
| `SetExecutionDispatcher` | 指定执行和恢复调度环境 |
| `SetTimerScheduler` | 为内置 Delay/Timer 指定宿主时间轮；传 nil 使用系统时钟 |
| `HotReload` | 重新加载、编译并安全替换图 |
| `GetGraphName` | 查询实例绑定的图名 |
| `ReleaseGraph` | 释放实例并取消其 Execution |
| `Close` | 关闭 Blueprint 和全部 Execution |
| `SetTraceLogger/SetTraceEnabled` | 配置执行 Trace |
| `SetDiagnosticSink` | 接收同步或异步 Execution 的结构化终态失败 |
| `Yield` | Native 节点挂起当前 VM |
| `Resume/ResumeTo` | 从指定 Exec 输出恢复 |

### 16.2 常见错误

| 错误 | 含义 |
| --- | --- |
| `ErrExecutionPending` | Result 调用时执行尚未结束 |
| `ErrExecutionCanceled` | Execution 被主动取消 |
| `ErrExecutionBudgetExceeded` | 步数或调用深度超过上限 |
| `ErrBlueprintClosed` | Blueprint 已关闭 |
| `ErrBlueprintInUse` | 存在实例或活动 Execution，禁止用 Init 重建运行时 |
| `ErrGraphNotFound` | graphID 不存在 |
| `ErrEntranceNotFound` | 入口 ID 不存在 |
| `ErrGraphReleased` | 图实例已释放 |
| `ErrExecutionRejected` | Dispatcher 拒绝任务 |
| `ErrExecutionSuspended` | Native 节点通知 VM 已成功 Yield；不是业务失败 |
| `ErrYieldInvalid` | Yield/Resume 协议、对象或目标端口非法 |
| `ErrYieldResumed` | 一次性 handle 已经恢复 |
| `ErrTimerKeyEmpty` | Timer Key 为空 |
| `ErrTimerKeyAlreadyExists` | 同一 GraphInstance 中该 Key 的 Timer 仍存在 |
| `ErrTimerDurationInvalid` | Duration 越界，或循环 Timer 的 Duration 不大于零 |

出现错误时优先保留图名、graphID、entranceID、节点 ID、节点名称、Execution ID 和错误链；不要只记录一条没有上下文的字符串。

`BlueprintError` 实现 `Unwrap()`，可以继续使用 `errors.Is/As` 判断 `ErrEntranceNotFound`、`ErrExecutionBudgetExceeded` 等根因。解析和编译错误会携带源文件路径；Native 节点、Sequence、循环、函数调用/返回、数据生产者和异步恢复 panic 的执行错误会尽量携带节点与 PC。`BlueprintTraceEvent` 同时提供 `ExecutionID`、`EntranceID`、`PC` 和 `Stage`，并包含 VM 控制节点事件。
