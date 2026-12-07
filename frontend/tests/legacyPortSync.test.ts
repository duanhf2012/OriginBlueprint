import { describe, expect, it } from 'vitest'
import { alignLegacyPorts, type LegacyPortSnapshot } from '../src/editor/legacyPortSync'

describe('legacy port alignment for node snapshots', () => {
  // 既有蓝图里的旧实例：放置时结点定义只有 3 个输入
  const stored: LegacyPortSnapshot[] = [
    { key: 'in0', label: '', type: 'exec' },
    { key: 'in1', label: '自己Id', type: 'integer' },
    { key: 'in2', label: '门派类型筛选', type: 'array' }
  ]
  const battleId: LegacyPortSnapshot = { key: 'in3', label: '战场Id', type: 'integer' }

  it('appends ports added to the node definition after the instance was placed', () => {
    const current = [...stored, battleId]
    expect(alignLegacyPorts(stored, current)).toEqual(current)
  })

  it('keeps the persisted entry for ports both sides know instead of the current label', () => {
    const current = [stored[0], { key: 'in1', label: 'Self Id', type: 'integer' }, stored[2], battleId]
    const aligned = alignLegacyPorts(stored, current)
    expect(aligned.map(port => port.key)).toEqual(['in0', 'in1', 'in2', 'in3'])
    expect(aligned[1]).toBe(stored[1])
    expect(aligned[3]).toBe(battleId)
  })

  it('inserts a definition port added in the middle at its definition position', () => {
    // 端口键即端口 Id：旧实例放置时定义的端口 Id 为 0、1、3，之后定义在中间补了 Id=2 的端口
    const oldInstance = [stored[0], stored[1], { key: 'in3', label: '门派类型筛选', type: 'array' }]
    const added: LegacyPortSnapshot = { key: 'in2', label: '新增筛选', type: 'boolean' }
    const current = [oldInstance[0], oldInstance[1], added, oldInstance[2]]
    const aligned = alignLegacyPorts(oldInstance, current)
    expect(aligned.map(port => port.key)).toEqual(['in0', 'in1', 'in2', 'in3'])
    expect(aligned[2]).toBe(added)
    expect(aligned[3]).toBe(oldInstance[2])
  })

  it('keeps ports removed from the definition at the end instead of dropping them', () => {
    const current = [stored[0], stored[2], battleId]
    const aligned = alignLegacyPorts(stored, current)
    expect(aligned.map(port => port.key)).toEqual(['in0', 'in2', 'in3', 'in1'])
    expect(aligned[3]).toBe(stored[1])
  })

  it('returns the current ports when the instance has no persisted list', () => {
    const current = [...stored, battleId]
    expect(alignLegacyPorts([], current)).toEqual(current)
  })

  it('is a no-op when the persisted list already matches the definition', () => {
    const current = [...stored]
    const aligned = alignLegacyPorts(stored, current)
    expect(aligned).toEqual(stored)
    expect(aligned.every((port, index) => port === stored[index])).toBe(true)
  })

  it('covers the GetTargetsByCamp instance saved before the battle id port existed', () => {
    const old = Array.from({ length: 8 }, (_, index) => ({ key: `in${index}`, label: `port${index}`, type: index === 0 ? 'exec' : 'integer' }))
    const definition = [...old, { key: 'in8', label: '战场Id', type: 'integer' }]
    const aligned = alignLegacyPorts(old, definition)
    expect(aligned).toHaveLength(9)
    expect(aligned[8]).toEqual({ key: 'in8', label: '战场Id', type: 'integer' })
    expect(aligned.slice(0, 8)).toEqual(old)
  })
})
