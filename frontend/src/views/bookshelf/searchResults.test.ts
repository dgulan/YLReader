import { expect, it } from 'vitest'
import { canonicalAuthorKey, canonicalBookKey, cleanSearchBookTitle, groupSearchResults, sortSearchResults, filterMultiSource, normalizedBookAuthor } from './searchResults'

it('groups normalized title and author, while keeping distinct authors and selectable sources', () => {
  const first = { source_id: 'a', book_url: 'https://a.example/book', name: 'Ａ 记', author: '甲' }
  const groups = groupSearchResults([
    { source_id: 'a', source_name: '快源', items: [first, first] },
    { source_id: 'b', source_name: '慢源', items: [
      { ...first, source_id: 'b', book_url: 'https://b.example/1', name: 'a  记', author: '甲 ' },
      { ...first, source_id: 'b', book_url: 'https://b.example/2', author: '乙' },
    ] },
  ])
  expect(groups.map(group => group.variants.map(variant => variant.source))).toEqual([['快源', '慢源'], ['慢源']])
})

it('ranks exact, prefix or exact author, contains, then other; ties prefer more variants and preserve arrival', () => {
  const response = (source_id: string, names: [string,string][]) => ({ source_id, source_name: source_id, items: names.map(([name,author], i)=>({source_id,book_url:'https://fixture.invalid/'+source_id+'/'+i,name,author})) })
  const groups = groupSearchResults([
    response('a',[['其他','甲'],['前缀词','乙'],['包含关键词的书','丙'],['关键词','作者甲'],['关键词','作者乙'],['关键词前传','丁'],['另一部','关键词'],['关键词续集','戊']]),
    response('b',[['关键词','作者乙'],['关键词前传','丁'],['其他','甲']]),
  ])
  const key = (rows: typeof groups) => rows.map(r=>r.variants[0]!.book.name + '/' + r.variants[0]!.book.author)
  expect(key(sortSearchResults(groups,' 关键词 ','relevance'))).toEqual(['关键词/作者乙','关键词/作者甲','关键词前传/丁','另一部/关键词','关键词续集/戊','包含关键词的书/丙','其他/甲','前缀词/乙'])
  expect(key(sortSearchResults(groups,'关键词','sources_desc')).slice(0,3)).toEqual(['其他/甲','关键词/作者乙','关键词前传/丁'])
  expect(key(sortSearchResults(groups,'关键词','arrival'))).toEqual(key(groups))
  expect(key(groups)).toEqual(['其他/甲','前缀词/乙','包含关键词的书/丙','关键词/作者甲','关键词/作者乙','关键词前传/丁','另一部/关键词','关键词续集/戊'])
  expect(filterMultiSource(groups,true).map(g=>g.variants.length)).toEqual([2,2,2])
  expect(filterMultiSource(groups,false)).toEqual(groups)
})

it('normalizes full-width, casing and whitespace, and treats empty terms as no relevance', () => {
  const groups=groupSearchResults([{source_id:'a',source_name:'a',items:[
    {name:'Alpha sequel',author:'x',source_id:'a',book_url:'https://fixture.invalid/1'},
    {name:'ＡＬＰＨＡ',author:'x',source_id:'a',book_url:'https://fixture.invalid/2'},
  ]}])
  expect(sortSearchResults(groups,' alpha ','relevance')[0]).toBe(groups[1])
  expect(sortSearchResults(groups,'  ','relevance')).toEqual(groups)
})

it('P2-20 counts distinct source ids rather than URLs for filter and ties',()=>{
 const items=(id:string,author:string,n:number)=>Array.from({length:n},(_,i)=>({name:'关键词',author,source_id:id,book_url:'https://fixture.invalid/'+id+'/'+author+'/'+i}))
 const groups=groupSearchResults([{source_id:'a',source_name:'A',items:[...items('a','甲',3),...items('a','乙',1)]},{source_id:'b',source_name:'B',items:items('b','乙',1)}])
 expect(filterMultiSource(groups,true)).toEqual([groups[1]])
 expect(sortSearchResults(groups,'关键词','sources_desc')).toEqual([groups[1],groups[0]])
 expect(sortSearchResults(groups,'关键词','relevance')).toEqual([groups[1],groups[0]])
})

it('normalizes author prefixes, parenthesized 著 suffixes, and zero-width characters', () => {
  expect(normalizedBookAuthor('作者：不偷半日闲')).toBe('不偷半日闲')
  expect(normalizedBookAuthor('作者: 不偷半日闲')).toBe('不偷半日闲')
  expect(normalizedBookAuthor('不偷半日闲（著）')).toBe('不偷半日闲')
  expect(normalizedBookAuthor('不偷半日闲 (著)')).toBe('不偷半日闲')
  expect(normalizedBookAuthor('不偷\u200b半日闲 著')).toBe('不偷半日闲')
  expect(canonicalAuthorKey('不偷\u2060 半日闲')).toBe('不偷半日闲')
  expect(canonicalAuthorKey('不偷\u00AD·半日闲')).toBe('不偷半日闲')
  expect(canonicalAuthorKey('J. K. Rowling')).toBe(canonicalAuthorKey('J.K.Rowling'))
})

it('aligns canonical keys with Go textnorm and cleans outgoing search keywords without mangling readable titles', () => {
  expect(canonicalBookKey('《从金刚功\u2060开始 肉身成圣》')).toBe('从金刚功开始肉身成圣')
  expect(canonicalBookKey('从金刚功开始肉身成圣')).toBe('从金刚功开始肉身成圣')
  // Shared Go textnorm parity vectors (see backend/internal/pkg/textnorm/parity_vectors_test.go).
  expect(canonicalBookKey('A\u2028B')).toBe('a\u2028b')
  expect(canonicalBookKey('A\u2029B')).toBe('a\u2029b')
  expect(canonicalBookKey('e \u0301')).toBe('e\u0301')
  expect(canonicalBookKey('ΟΣ')).toBe('οσ')
  expect(canonicalBookKey('\u0130')).toBe('i')
  expect(canonicalAuthorKey('A\u2028B')).toBe('ab')
  expect(canonicalAuthorKey('A\u2029B')).toBe('ab')
  expect(canonicalAuthorKey('e \u0301')).toBe('\u00e9')
  expect(canonicalAuthorKey('ΟΣ')).toBe('οσ')
  expect(canonicalAuthorKey('\u0130')).toBe('i')
  expect(canonicalAuthorKey('作者：不偷\u200b半日闲（著）')).toBe('不偷半日闲')
  // NEW-22 stream-safe combining runs (>30 consecutive non-starters insert U+034F matching Go x/text/unicode/norm).
  expect(canonicalBookKey('A' + '\u0301'.repeat(30))).toBe('\u00e1' + '\u0301'.repeat(29))
  expect(canonicalBookKey('A' + '\u0301'.repeat(32))).toBe('\u00e1' + '\u0301'.repeat(29) + '\u034f\u0301\u0301')
  expect(canonicalBookKey('a' + '\u0300'.repeat(31) + 'Z')).toBe('\u00e0' + '\u0300'.repeat(29) + '\u034f\u0300z')
  expect(canonicalAuthorKey('A' + '\u0301'.repeat(32))).toBe('\u00e1' + '\u0301'.repeat(29) + '\u034f\u0301\u0301')
  expect(canonicalAuthorKey('a' + '\u0300'.repeat(31) + 'Z')).toBe('\u00e0' + '\u0300'.repeat(29) + '\u034f\u0300z')
  expect(cleanSearchBookTitle('《从金刚功开始肉身成圣》')).toBe('从金刚功开始肉身成圣')
  expect(cleanSearchBookTitle('《从金刚功\u200b开始\u2060肉身成圣》')).toBe('从金刚功开始肉身成圣')
  expect(cleanSearchBookTitle('  Harry   Potter  ')).toBe('Harry Potter')
  expect(cleanSearchBookTitle('《前传》《后传》')).toBe('《前传》《后传》')
})

it('NEW-28 matches Go NormalizeBook and NormalizeAuthor at stream-safe boundaries', () => {
  const acute = '\u0301', join = '\u034f'
  const vectors = [
    // The dot below must not reorder before the first 30 accents.
    ['a' + acute.repeat(30) + '\u0323', 'á' + acute.repeat(29) + join + '\u0323'],
    // U+0344 decomposes into two marks. Neither may be left before CGJ.
    ['a' + acute.repeat(29) + '\u0344', 'á' + acute.repeat(28) + join + '\u0308\u0301'],
    ['á' + acute.repeat(30), 'á' + acute.repeat(29) + join + acute],
    ['각' + acute.repeat(29), '각' + acute.repeat(28) + join + acute],
    ['\u1100' + '\u1161'.repeat(31), '가' + '\u1161'.repeat(29) + join + '\u1161'],
    ['\u314f'.repeat(31), '\u1161'.repeat(30) + join + '\u1161'],
    ...['\u1161', '\u1175', '\u11a8', '\u11c2', '\u09be'].map(ch => [ch.repeat(31), ch.repeat(30) + join + ch]),
  ]
  for (const [input, expected] of vectors) {
    expect(canonicalBookKey(input)).toBe(expected)
    expect(canonicalAuthorKey(input)).toBe(expected)
  }
})
