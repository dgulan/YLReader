import { originalJsonDocument, type Model } from '@/api/client'
import { preserveSourceUpdate } from '@/api/reader'
export function jsonObject(text: string): Record<string, unknown> {
  const parsed: unknown = JSON.parse(text)
  if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) throw new Error('规则和请求头必须是 JSON 对象')
  return parsed as Record<string, unknown>
}
// Extract top-level raw values from a validated response, without decoding
// numeric tokens to JavaScript Number. The scanner skips strings and nested
// objects/arrays; JSON.parse is used only for field names.
export function sourceObjectText(source: Model<'Source'>, wanted: 'rules' | 'header'): string {
  const raw = originalJsonDocument(source)
  if (raw === undefined) return JSON.stringify(source[wanted] ?? {}, null, 2)
  let i = raw.indexOf('{') + 1
  const whitespace = () => { while (/\s/.test(raw[i] ?? '') && i < raw.length) i++ }
  const stringEnd = () => { i++; while (i < raw.length) { const c = raw[i++]; if (c === '\\') i++; else if (c === '"') break } }
  let result: string | undefined
  while (i < raw.length) {
    whitespace()
    if (raw[i] === '}') break
    const start = i; stringEnd()
    const key: string = JSON.parse(raw.slice(start, i))
    whitespace(); i++; whitespace()
    const valueStart = i
    let depth = 0
    while (i < raw.length) {
      const c = raw[i]
      if (c === '"') { stringEnd(); continue }
      if (depth === 0 && (c === ',' || c === '}')) break
      if (c === '{' || c === '[') depth++
      if (c === '}' || c === ']') depth--
      i++
    }
    if (key === wanted) result = raw.slice(valueStart, i).trim()
    if (raw[i] === ',') i++; else break
  }
  if (result === undefined || result === 'null') return '{}'
  jsonObject(result)
  return result
}
export function sourcePatch(version: number, name: string, group: string, enabled: boolean, rules: string, header: string, saved?: { rules: string; header: string; name?:string; group?:string; enabled?:boolean }): Model<'SourceUpdate'> {
  if (!name.trim()) throw new Error('书源名称不能为空')
  const patch: Model<'SourceUpdate'> = { version }
  if(saved?.name===undefined || name.trim()!==saved.name)patch.book_source_name=name.trim()
  if(saved?.group===undefined || group!==saved.group)patch.book_source_group=group
  if(saved?.enabled===undefined || enabled!==saved.enabled)patch.enabled=enabled
  const raw: { rules?: string; header?: string } = {}
  if (!saved || rules !== saved.rules) { patch.rules = jsonObject(rules); raw.rules = rules }
  if (!saved || header !== saved.header) { patch.header = jsonObject(header); raw.header = header }
  return preserveSourceUpdate(patch, raw)
}
