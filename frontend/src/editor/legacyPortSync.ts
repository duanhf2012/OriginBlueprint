export interface LegacyPortSnapshot {
  key: string
  label: string
  type: string
}

// 把实例保存的端口清单与结点当前端口（按 nodes 目录的当前定义渲染）对齐，用于写快照。
// 结点定义新增端口后，既有蓝图里的旧实例仍带着放置当时的清单；引擎与校验只认这份清单，
// 缺项会让新端口的连线报“端口不存在”、保存出的文件无法加载。
// 规则：顺序与键以当前端口为准；清单里已有的端口沿用原条目（不改 label/type）；
// 当前定义里已没有的旧端口不丢弃，统一留在末尾。
export function alignLegacyPorts(stored: readonly LegacyPortSnapshot[], current: readonly LegacyPortSnapshot[]): LegacyPortSnapshot[] {
  const storedByKey = new Map(stored.map(port => [port.key, port]))
  const currentKeys = new Set(current.map(port => port.key))
  const used = new Set<string>()
  const result: LegacyPortSnapshot[] = []
  // 步骤：按当前端口顺序输出，已有条目原样沿用，缺的端口用当前定义渲染出的条目补上
  for (const port of current) {
    const existing = storedByKey.get(port.key)
    if (existing && !used.has(port.key)) {
      used.add(port.key)
      result.push(existing)
    } else {
      result.push(port)
    }
  }
  // 步骤：当前定义里没有的旧端口保留在末尾，避免静默丢失
  for (const port of stored) {
    if (!used.has(port.key) && !currentKeys.has(port.key)) result.push(port)
  }
  return result
}
