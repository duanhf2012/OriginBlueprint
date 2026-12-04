package blueprint

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"sync/atomic"
)

// Blueprint 是蓝图库的入口对象，负责加载编译图、创建实例并分发执行请求。
//
// 编译后的执行树由多个实例共享，实例自身只保存运行期上下文。
type Blueprint struct {
	mu             sync.RWMutex
	graphs         map[string]*CompiledGraph
	instances      map[int64]*GraphInstance
	execFactories  []func() IExecNode
	module         IBlueprintModule
	logger         IBlueprintLogger
	traceEnabled   bool
	traceLogger    BlueprintTraceLogger
	diagnosticSink BlueprintDiagnosticSink
	execDefPath    string
	graphPath      string
	seedID         int64
	dispatcher     ExecutionDispatcher
	executions     map[uint64]*Execution
	executionSeed  uint64
	timerScheduler TimerScheduler
	closed         bool
}

// GraphInstance 保存单个 Create 实例的生命周期和显式 instance-scope 变量。
type GraphInstance struct {
	name        string
	graphID     int64
	lifecycleMu sync.Mutex
	released    bool
	releasedCh  chan struct{}
	leases      int
	timerSeq    uint64
	timers      map[string]*instanceTimer
	variableMu  sync.RWMutex
	variables   map[instanceVariableKey]IPort
}

// HotReloadResult 描述一次热加载应用到运行时后的结果。
type HotReloadResult struct {
	GraphCount int
}

// hotReloadPlan 保存已经在后台完成解析和编译的新蓝图集合。
//
// 调用 apply 时只做短时间指针替换，适合投递回服务器主协程执行。
type hotReloadPlan struct {
	blueprint *Blueprint
	graphs    map[string]*CompiledGraph
	result    HotReloadResult
}

// apply 将已编译的新蓝图集合应用到运行时。
func (p *hotReloadPlan) apply() HotReloadResult {
	if p == nil || p.blueprint == nil {
		return HotReloadResult{}
	}
	b := p.blueprint
	b.mu.Lock()
	defer b.mu.Unlock()
	b.ensureLocked()
	result := p.result
	if p.graphs == nil {
		return result
	}
	for _, instance := range b.instances {
		if instance != nil {
			instance.ensureVariableDefaults(p.graphs[instance.name])
		}
	}
	b.graphs = p.graphs
	return result
}

// AddCompiledGraph 手动加入一份已经编译完成的蓝图。
func (b *Blueprint) AddCompiledGraph(name string, graph *CompiledGraph) {
	if name == "" || graph == nil {
		return
	}
	ensureVMProgram(graph)
	b.mu.Lock()
	defer b.mu.Unlock()
	b.ensureLocked()
	b.graphs[name] = graph
	for _, instance := range b.instances {
		if instance != nil && instance.name == name {
			instance.ensureVariableDefaults(graph)
		}
	}
}

// Create 创建一个蓝图实例并返回实例 ID。
//
// 同名蓝图的多个实例共享 CompiledGraph，但变量互相隔离。
func (b *Blueprint) Create(graphName string) int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.ensureLocked()
	if b.closed {
		return 0
	}
	compiled := b.graphs[graphName]
	if compiled == nil {
		return 0
	}
	graphID := atomic.AddInt64(&b.seedID, 1)
	b.instances[graphID] = &GraphInstance{
		name:       graphName,
		graphID:    graphID,
		releasedCh: make(chan struct{}),
	}
	b.instances[graphID].ensureVariableDefaults(compiled)
	return graphID
}

// Close 关闭 Blueprint，并取消全部实例和仍未完成的执行。
func (b *Blueprint) Close() error {
	b.mu.Lock()
	b.ensureLocked()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	b.closed = true
	instances := make([]*GraphInstance, 0, len(b.instances))
	for _, instance := range b.instances {
		instances = append(instances, instance)
	}
	executions := make([]*Execution, 0, len(b.executions))
	for _, execution := range b.executions {
		executions = append(executions, execution)
	}
	b.instances = map[int64]*GraphInstance{}
	b.executions = map[uint64]*Execution{}
	b.mu.Unlock()

	for _, instance := range instances {
		instance.markReleased()
	}
	for _, execution := range executions {
		execution.cancelWith(ErrBlueprintClosed)
	}
	return nil
}

// Do 从指定入口执行蓝图实例。
//
// 每次调用都会创建轻量 Graph 运行对象和独立的局部变量上下文。
func (b *Blueprint) Do(graphID int64, entranceID int64, args ...any) (PortArray, error) {
	return b.DoContext(context.Background(), graphID, entranceID, args...)
}

// TriggerEvent 兼容旧接口，用入口 ID 触发一次蓝图事件。
func (b *Blueprint) TriggerEvent(graphID int64, eventID int64, args ...any) error {
	_, err := b.Do(graphID, eventID, args...)
	return err
}

// ReleaseGraph 释放实例并取消仍未完成的执行。
func (b *Blueprint) ReleaseGraph(graphID int64) {
	b.mu.Lock()
	instance := b.instances[graphID]
	delete(b.instances, graphID)
	executions := make([]*Execution, 0)
	for _, execution := range b.executions {
		if execution.graphID == graphID {
			executions = append(executions, execution)
		}
	}
	b.mu.Unlock()

	if instance == nil {
		return
	}
	instance.markReleased()
	for _, execution := range executions {
		execution.cancelWith(ErrGraphReleased)
	}

}

// ResetInstanceState 复位图实例的运行态：取消该实例全部定时器，并将 instance 级变量恢复为编译期默认值。
// 与 ReleaseGraph 不同，实例不销毁、graphId 保持有效，下一次触发可继续复用；
// 供宿主在"活动结束"等边界清理跨触发残留（定时器空转、变量跨期残留）。
// 蓝图为空或已关闭返回 ErrBlueprintClosed；图实例不存在返回 ErrGraphNotFound；已释放实例复位为幂等 no-op。
func (b *Blueprint) ResetInstanceState(graphID int64) error {
	if b == nil {
		return ErrBlueprintClosed
	}
	// 步骤1：短锁取实例与编译图，避免与 Create/Release 并发窗口
	b.mu.RLock()
	if b.closed {
		b.mu.RUnlock()
		return ErrBlueprintClosed
	}
	instance := b.instances[graphID]
	var compiled *CompiledGraph
	if instance != nil {
		compiled = b.graphs[instance.name]
	}
	b.mu.RUnlock()
	if instance == nil {
		return ErrGraphNotFound
	}
	// 步骤2：执行运行态复位
	instance.resetState(compiled)
	return nil
}

func (i *GraphInstance) tryAcquireLease() bool {
	if i == nil {
		return false
	}
	i.lifecycleMu.Lock()
	defer i.lifecycleMu.Unlock()
	if i.released {
		return false
	}
	i.leases++
	return true
}

func (i *GraphInstance) releaseLease() {
	if i == nil {
		return
	}
	i.lifecycleMu.Lock()
	if i.leases > 0 {
		i.leases--
	}
	clearVariables := i.released && i.leases == 0
	i.lifecycleMu.Unlock()
	if clearVariables {
		i.clearVariables()
	}
}

func (i *GraphInstance) markReleased() {
	if i == nil {
		return
	}
	i.lifecycleMu.Lock()
	if !i.released {
		i.released = true
		if i.releasedCh == nil {
			i.releasedCh = make(chan struct{})
		}
		close(i.releasedCh)
	}
	timers := make([]ScheduledTimer, 0, len(i.timers))
	for _, timer := range i.timers {
		if timer != nil && timer.scheduled != nil {
			timers = append(timers, timer.scheduled)
		}
	}
	clear(i.timers)
	i.timers = nil
	clearVariables := i.leases == 0
	i.lifecycleMu.Unlock()
	for _, timer := range timers {
		timer.Cancel()
	}
	if clearVariables {
		i.clearVariables()
	}
}

// resetState 在不释放实例的前提下清理运行态：取消全部定时器，并把 instance 级变量恢复为编译期默认值。
// 与 markReleased 不同，实例保持存活（released 不置位），graphId 与后续触发不受影响。
func (i *GraphInstance) resetState(compiled *CompiledGraph) {
	if i == nil {
		return
	}
	// 步骤1：定时器先从注册表摘除再 Cancel，在途 fire 因 timers[key] 已不存在被生命周期校验拒绝
	i.lifecycleMu.Lock()
	timers := make([]ScheduledTimer, 0, len(i.timers))
	for _, timer := range i.timers {
		if timer != nil && timer.scheduled != nil {
			timers = append(timers, timer.scheduled)
		}
	}
	clear(i.timers)
	i.timers = nil
	i.lifecycleMu.Unlock()
	for _, timer := range timers {
		timer.Cancel()
	}
	// 步骤2：变量清空后按编译期默认值重建，等价于 Create 之后的初始状态
	i.clearVariables()
	i.ensureVariableDefaults(compiled)
}

func (i *GraphInstance) ensureVariableDefaults(compiled *CompiledGraph) {
	if i == nil || compiled == nil {
		return
	}
	i.variableMu.Lock()
	defer i.variableMu.Unlock()
	if i.variables == nil {
		i.variables = make(map[instanceVariableKey]IPort)
	}
	for _, plan := range compiled.variablePlans {
		if plan.Scope != VariableScopeInstance || plan.Default == nil {
			continue
		}
		if _, exists := i.variables[plan.InstanceKey]; !exists {
			i.variables[plan.InstanceKey] = plan.Default.Clone()
		}
	}
}

func (i *GraphInstance) getVariable(key instanceVariableKey) IPort {
	if i == nil {
		return nil
	}
	i.variableMu.RLock()
	defer i.variableMu.RUnlock()
	value := i.variables[key]
	if value == nil {
		return nil
	}
	return value.Clone()
}

func (i *GraphInstance) setVariable(key instanceVariableKey, value IPort) bool {
	if i == nil || value == nil {
		return false
	}
	i.variableMu.Lock()
	defer i.variableMu.Unlock()
	if _, exists := i.variables[key]; !exists {
		return false
	}
	i.variables[key] = value.Clone()
	return true
}

func (i *GraphInstance) clearVariables() {
	if i == nil {
		return
	}
	i.variableMu.Lock()
	clear(i.variables)
	i.variables = nil
	i.variableMu.Unlock()
}

// SetLoadPaths 重新指定后续热加载读取的节点定义目录和蓝图目录，供配置目录整体切换后指向新目录。
//
// 本方法只修改目录记录，不加载蓝图；之后调用 HotReload 才会从新目录读取并替换图池。
// 目录记录与加载不是原子的：HotReload 失败时目录记录不会回退，仍指向新目录（图池保持不变），
// 需要回到旧目录时由调用方再次调用本方法设回。任一目录为空时不生效，避免把热加载变成空操作。
func (b *Blueprint) SetLoadPaths(execDefFilePath string, graphFilePath string) {
	// 步骤：目录必须成对非空，任一为空会让后续热加载读不到任何文件
	if execDefFilePath == "" || graphFilePath == "" {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.execDefPath = execDefFilePath
	b.graphPath = graphFilePath
}

// GetLoadPaths 返回当前热加载沿用的节点定义目录与蓝图目录，即 Init 或 SetLoadPaths 最近一次设置的值。
// 供宿主打日志追踪热加载实际读取的目录，不改变任何状态。
func (b *Blueprint) GetLoadPaths() (string, string) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.execDefPath, b.graphPath
}

// prepareHotReload 在调用方协程中重新读取节点定义和蓝图文件，并编译为可应用的热加载计划。
//
// 该阶段不替换当前运行中的蓝图；只有应用返回计划时才会短锁替换关键指针。
func (b *Blueprint) prepareHotReload() (*hotReloadPlan, error) {
	b.mu.RLock()
	execDefPath := b.execDefPath
	graphPath := b.graphPath
	execFactories := append([]func() IExecNode(nil), b.execFactories...)
	b.mu.RUnlock()

	if execDefPath == "" || graphPath == "" {
		return &hotReloadPlan{blueprint: b}, nil
	}
	registry := NewRegistry()
	factories := append(BuiltinExecNodeFactories(), execFactories...)
	if err := loadDefinitionDir(registry, execDefPath, factories); err != nil {
		return nil, err
	}
	graphs, err := loadGraphDir(registry, graphPath)
	if err != nil {
		return nil, err
	}
	return &hotReloadPlan{
		blueprint: b,
		graphs:    graphs,
		result:    HotReloadResult{GraphCount: len(graphs)},
	}, nil
}

// HotReload 重新读取节点定义和蓝图文件，编译成功后短锁替换运行时关键指针。
//
// 该方法是线程安全的，可以直接放到业务协程或 goroutine 中调用；热加载期间并发 Do
// 会继续使用进入 Do 时取得的编译图，不会被中途替换。解析或编译失败时返回错误，并保留
// 当前正在使用的旧蓝图不变。
func (b *Blueprint) HotReload() (*HotReloadResult, error) {
	plan, err := b.prepareHotReload()
	if err != nil {
		return nil, err
	}
	result := plan.apply()
	return &result, nil
}

// GetLogger 返回初始化时传入的日志对象。
func (b *Blueprint) GetLogger() IBlueprintLogger {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.logger
}

// GetGraphName 返回实例绑定的蓝图名称。
func (b *Blueprint) GetGraphName(graphID int64) string {
	b.mu.RLock()
	defer b.mu.RUnlock()
	instance := b.instances[graphID]
	if instance == nil {
		return ""
	}
	return instance.name
}

// GraphEntrances 返回实例对应蓝图的全部入口ID，按升序排列的只读快照。
//
// 实例经名称关联图池，热加载替换图池后本方法自然返回新快照的入口集合。
// graphID 无效或实例已释放时返回 nil, false。
func (b *Blueprint) GraphEntrances(graphID int64) ([]int64, bool) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	instance := b.instances[graphID]
	if instance == nil {
		return nil, false
	}
	compiled := b.graphs[instance.name]
	if compiled == nil {
		return nil, false
	}
	ids := make([]int64, 0, len(compiled.Entrances))
	for id := range compiled.Entrances {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids, true
}

func (b *Blueprint) ensure() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.ensureLocked()
}

func (b *Blueprint) ensureLocked() {
	if b.graphs == nil {
		b.graphs = map[string]*CompiledGraph{}
	}
	if b.instances == nil {
		b.instances = map[int64]*GraphInstance{}
	}
	if b.executions == nil {
		b.executions = map[uint64]*Execution{}
	}
}

func (b *Blueprint) mustGraph(graphID int64) (*GraphInstance, error) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	graph := b.instances[graphID]
	if graph == nil {
		return nil, fmt.Errorf("can not find graph:%d", graphID)
	}
	return graph, nil
}
