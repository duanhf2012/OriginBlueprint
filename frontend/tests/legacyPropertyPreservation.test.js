import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { dirname, resolve } from 'node:path'

function assert(value, message) {
  if (!value) throw new Error(message)
}

const __dirname = dirname(fileURLToPath(import.meta.url))
const source = readFileSync(resolve(__dirname, '../src/editor/createEditor.ts'), 'utf8')

function findFunctionBody(source, functionName) {
  let start = source.indexOf(`async function ${functionName}(`)
  if (start < 0) {
    start = source.indexOf(`function ${functionName}(`)
    if (start < 0) throw new Error(`function ${functionName} not found`)
  }
  const braceStart = source.indexOf('{', start)
  let depth = 0
  for (let i = braceStart; i < source.length; i++) {
    if (source[i] === '{') depth++
    if (source[i] === '}') depth--
    if (depth === 0) return source.slice(start, i + 1)
  }
  throw new Error(`could not find end of function ${functionName}`)
}

const restoreBody = findFunctionBody(source, 'restore')
const pasteBody = findFunctionBody(source, 'paste')
const applyPropertiesBody = findFunctionBody(source, 'applyNodeProperties')

assert(restoreBody.includes('applyNodeProperties(node, item.properties)'), 'restore must apply persisted node properties')
assert(pasteBody.includes('applyNodeProperties(node, item.properties)'), 'paste must apply clipboard node properties')

assert(applyPropertiesBody.includes('properties?.legacyClass || node.legacyClass || resolveNodeLegacyClass'), 'node property restoration must preserve an existing legacyClass before using the registry fallback')
assert(applyPropertiesBody.includes('node.legacyInputs = properties.legacyInputs.map'), 'node property restoration must clone persisted legacyInputs without erasing generated fallback ports')
assert(applyPropertiesBody.includes('node.legacyOutputs = properties.legacyOutputs.map'), 'node property restoration must clone persisted legacyOutputs without erasing generated fallback ports')

const snapshotBody = findFunctionBody(source, 'snapshot')
assert(snapshotBody.includes('legacyInputs: legacyInputsForSnapshot(node)'), 'snapshot must serialize legacyInputs')
assert(snapshotBody.includes('legacyOutputs: legacyOutputsForSnapshot(node)'), 'snapshot must serialize legacyOutputs')

// 结点定义新增端口后，既有蓝图里的旧实例带着旧清单：快照必须把清单与当前定义渲染出的端口对齐，
// 否则新端口连线上报“端口不存在”，保存出的文件因 values 有新端口而清单没有，引擎无法加载。
const inputsForSnapshotBody = findFunctionBody(source, 'legacyInputsForSnapshot')
const outputsForSnapshotBody = findFunctionBody(source, 'legacyOutputsForSnapshot')
const portsForSnapshotBody = findFunctionBody(source, 'legacyPortsForSnapshot')
assert(inputsForSnapshotBody.includes('legacyPortsForSnapshot(node, node.legacyInputs, node.inputs)'), 'input snapshots must go through the shared legacy port rule')
assert(outputsForSnapshotBody.includes('legacyPortsForSnapshot(node, node.legacyOutputs, node.outputs)'), 'output snapshots must go through the shared legacy port rule')
assert(portsForSnapshotBody.includes("startsWith('origin.custom.')") && portsForSnapshotBody.includes('alignLegacyPorts(stored ?? [], legacyPortsFromNodePorts(ports))'), 'custom node snapshots must align the persisted port list with the ports rendered from the current definition')
assert(portsForSnapshotBody.includes('return stored ?? (shouldSnapshotLegacyPorts(node) ? legacyPortsFromNodePorts(ports) : undefined)'), 'other node kinds must keep writing their persisted port list unchanged')

console.log('legacyPropertyPreservation tests passed')
