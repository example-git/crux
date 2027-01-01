import type { Message, Part } from './types.ts';
import { parseTaskNotification } from './notifications.ts';

export function toolSearchText(part: Part): string {
  if (part.type === 'tool_call') return [part.data.name, part.data.input].join('\n');
  if (part.type === 'tool_result') return part.data.content ?? '';
  return '';
}

export function transcriptText(message: Message, includeTools: boolean) {
  if (!includeTools && message.role === 'tool') return '';
  const text = message.parts.filter(part => part.type === 'text').map(part => part.data.text ?? '').join('\n');
  if (!includeTools) return parseTaskNotification(text) ? '' : text;
  const tools = message.parts.map(toolSearchText).filter(Boolean);
  return tools.length ? [text, ...tools].filter(Boolean).join('\n') : text;
}

const blockSize = 8192;
const probeLength = 32;

function bit(text: string, i: number, words: number) {
  const gram = Math.imul(text.charCodeAt(i), 65599) + text.charCodeAt(i + 1);
  const hash = Math.imul(Math.imul(gram, 65599) + text.charCodeAt(i + 2), 0x9e3779b1);
  return ((hash ^ (hash >>> 16)) >>> 0) % (words * 32);
}

function indexText(text: string) {
  const blocks: Uint32Array[] = [];
  for (let start = 0; start < text.length; start += blockSize) {
    // Include the entire probe for matches starting just before a boundary.
    const end = Math.min(text.length, start + blockSize + probeLength - 1);
    const bits = new Uint32Array(Math.ceil((end - start) / 64));
    for (let i = start; i + 2 < end; i++) {
      const b = bit(text, i, bits.length);
      bits[b >>> 5] |= 1 << (b & 31);
    }
    blocks.push(bits);
  }
  return blocks;
}

function candidate(bits: Uint32Array, query: string) {
  const end = Math.min(query.length, probeLength);
  for (let i = 0; i + 2 < end; i++) {
    const b = bit(query, i, bits.length);
    if (!(bits[b >>> 5] & (1 << (b & 31)))) return false;
  }
  return true;
}

export class TranscriptIndex {
  private entries = new Map<string, { blocks: Uint32Array[]; hit: boolean; generation: number }>();
  private query = '';
  private generation = 0;
  private includeTools = true;

  findMessages(ids: readonly string[], messages: Record<string, Message>, query: string, includeTools: boolean, signal?: AbortSignal) {
    if (this.includeTools !== includeTools) {
      this.clear();
      this.includeTools = includeTools;
    }
    return this.find(ids, id => messages[id] ? transcriptText(messages[id], includeTools) : '', query, signal);
  }

  invalidate(id: string) { this.entries.delete(id); }
  clear() { this.entries.clear(); this.query = ''; }

  async find(ids: readonly string[], read: (id: string) => string, term: string, signal?: AbortSignal) {
    const query = term.toLowerCase();
    if (!query.trim() || signal?.aborted) return [];
    if (query !== this.query) { this.query = query; this.generation++; }
    const generation = this.generation;
    const hits: string[] = [];
    let deadline = performance.now() + 5;
    for (const id of ids) {
      if (performance.now() >= deadline) {
        await new Promise(resolve => setTimeout(resolve, 0));
        if (signal?.aborted || generation !== this.generation) return [];
        deadline = performance.now() + 5;
      }
      const entry = this.entries.get(id);
      if (!entry) {
        const text = read(id).toLowerCase();
        const hit = text.includes(query);
        this.entries.set(id, { blocks: indexText(text), hit, generation });
        if (hit) hits.push(id);
        continue;
      }
      if (entry.generation !== generation) {
        let text: string | undefined;
        entry.hit = entry.blocks.some((bits, i) => {
          if (!candidate(bits, query)) return false;
          text ??= read(id).toLowerCase();
          const start = i * blockSize;
          return text.slice(start, start + blockSize + query.length - 1).includes(query);
        });
        entry.generation = generation;
      }
      if (entry.hit) hits.push(id);
    }
    return hits;
  }
}
