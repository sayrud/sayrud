import { Marked, type Token, type Tokens } from 'marked'

const marked = new Marked({ gfm: true, async: false })

/** Only the beginning is parsed, the cells and the cards show a few lines. */
const MAX_SOURCE = 1000

function inlineText(tokens: Token[] | undefined): string {
  return (tokens ?? [])
    .map((token) => {
      if (token.type === 'br') return '\n'
      if ('tokens' in token && token.tokens?.length) return inlineText(token.tokens)
      return 'text' in token ? String(token.text) : token.raw
    })
    .join('')
}

function blockLines(tokens: Token[]): string[] {
  return tokens.flatMap((token): string[] => {
    switch (token.type) {
      case 'space':
      case 'hr':
      case 'def':
        return []
      case 'list': {
        const { items, ordered, start } = token as Tokens.List
        return items.flatMap((item, i) => {
          const marker = item.task ? (item.checked ? '☑' : '☐') : ordered ? `${Number(start || 1) + i}.` : '•'
          const [first = '', ...rest] = blockLines(item.tokens)
          return [`${marker} ${first}`, ...rest]
        })
      }
      case 'blockquote':
        return blockLines((token as Tokens.Blockquote).tokens)
      case 'table': {
        const { header, rows } = token as Tokens.Table
        return [header, ...rows].map((cells) => cells.map((cell) => inlineText(cell.tokens)).join(' | '))
      }
      case 'code':
        return (token as Tokens.Code).text.split('\n')
      default:
        return ('tokens' in token && token.tokens ? inlineText(token.tokens) : token.raw).split('\n')
    }
  })
}

/** Text of the beginning of a Markdown document without the markup, for the cells and the cards. nameOf names the mentions `<@userID>`. */
export function markdownText(source: string, nameOf: (id: number) => string = () => ''): string {
  return blockLines(marked.lexer(source.slice(0, MAX_SOURCE)))
    .map((line) => line.trimEnd())
    .filter(Boolean)
    .join('\n')
    .replace(/<@(\d{1,16})>/g, (_match, id: string) => `@${nameOf(Number(id)) || id}`)
}
