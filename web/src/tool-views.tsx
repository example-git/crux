import { createEffect, createMemo, createSignal, For, Match, Show, Switch, type JSX } from 'solid-js';
import type { Part } from './types.ts';
import { Markdown } from './markdown.tsx';
import { compact, Icon } from './ui.tsx';

type Json = Record<string, any>;

function parseJSON(text: string): unknown {
  try { return JSON.parse(text); } catch { return undefined; }
}

function parseInput(input: string): Json {
  const value = parseJSON(input);
  return value && typeof value === 'object' && !Array.isArray(value) ? value as Json : {};
}

const isObject = (value: unknown): value is Json => Boolean(value) && typeof value === 'object' && !Array.isArray(value);

const toolLabels: Record<string, string> = {
  bash: 'Run', view: 'Read', edit: 'Edit', multiedit: 'Edit', write: 'Write', grep: 'Search', glob: 'Find files', ls: 'List', fetch: 'Fetch',
  agentic_fetch: 'Research', web_fetch: 'Research', agent: 'Agent', download: 'Download', todos: 'Update todos', sourcegraph: 'Code search', web_search: 'Web search',
  search: 'Search', codebase_search: 'Semantic search', jq: 'jq', script: 'Script', subagent_script: 'Subagents', imagegen: 'Generate image',
  task_list: 'List tasks', task_output: 'Task output', task_stop: 'Stop task', task_restart: 'Restart task', task_continue: 'Continue task',
  job_list: 'List jobs', job_output: 'Job output', job_kill: 'Stop job',
  lsp_diagnostics: 'Diagnostics', lsp_definition: 'Definition', lsp_references: 'References', lsp_symbols: 'Symbols', lsp_call_hierarchy: 'Call hierarchy',
  lsp_rename: 'Rename symbol', lsp_replace_symbol: 'Replace symbol', lsp_restart: 'Restart LSP',
  memory_list: 'Memory', memory_upsert: 'Save memory', memory_remove: 'Forget memory',
  project_create: 'Create project', project_status: 'Project status', project_update: 'Update project', project_notes: 'Project notes', project_complete: 'Complete project',
  enter_plan: 'Enter plan mode', exit_plan: 'Submit plan', complete_plan: 'Complete plan', update_goal: 'Update goal', question: 'Ask',
  skill_list: 'List skills', skill_load: 'Load skill', git_inspect: 'Git', crux_info: 'Crux info', crux_logs: 'Crux logs',
  list_mcp_resources: 'MCP resources', read_mcp_resource: 'Read MCP resource',
  tool_palette: 'Tools',
  traffic_capture: 'Capture traffic', traffic_logs: 'Traffic logs', traffic_log_detail: 'Traffic record', traffic_log_search: 'Search traffic',
};

const markdownResults = new Set(['agent', 'agentic_fetch', 'web_fetch', 'web_search', 'skill_load', 'memory_list', 'project_status', 'project_notes', 'crux_info', 'question', 'update_goal', 'exit_plan', 'complete_plan']);
const taskResults = new Set(['subagent_script', 'task_list', 'task_output', 'task_stop', 'task_restart', 'task_continue', 'job_list', 'job_output', 'job_kill']);

const scriptCall = /subagents\s*\.\s*(start|continue|wait|output|stop|list|types)\s*\(\s*(?:["'`]([\w-]+)["'`])?/g;

function scriptSummary(code: string) {
  const actions = [...new Set([...code.matchAll(scriptCall)].map(match => match[2] ? `${match[1]} ${match[2]}` : match[1]))];
  return actions.length ? actions.join(' · ') : code.trim();
}

const firstLine = (value: unknown) => String(value ?? '').trim().split('\n')[0].slice(0, 200);

export function toolSummary(name: string, input: Json) {
  switch (name) {
    case 'subagent_script': return firstLine(scriptSummary(String(input.code ?? '')));
    case 'script': return firstLine(Object.entries(input.variables ?? {}).map(([key, value]) => `${key}=${value}`).join(' '));
    case 'todos': {
      const todos = Array.isArray(input.todos) ? input.todos : [];
      const active = todos.find((todo: Json) => todo.status === 'in_progress');
      return `${todos.filter((todo: Json) => todo.status === 'completed').length}/${todos.length}${active ? ` · ${firstLine(active.active_form || active.content)}` : ''}`;
    }
    case 'update_goal': return firstLine(`${input.status ?? ''}${input.error ? ` · ${input.error}` : ''}`);
    case 'question': {
      const questions = Array.isArray(input.questions) ? input.questions : [];
      return firstLine(`${questions[0]?.question ?? ''}${questions.length > 1 ? ` (+${questions.length - 1} more)` : ''}`);
    }
    case 'memory_list': case 'memory_upsert': case 'memory_remove': return firstLine(`${input.scope ?? ''}${input.topic ? ` / ${input.topic}` : ''}`);
    case 'git_inspect': return firstLine(`${input.action ?? ''} ${input.path ?? input.revision ?? ''}`);
    case 'tool_palette': {
      const list = Array.isArray(input.tools) ? input.tools.join(', ') : '';
      return firstLine(`${input.action ?? ''}${list ? ` · ${list}` : ''}`);
    }
    case 'task_continue': return firstLine(`${input.task_id ?? ''} · ${input.prompt ?? ''}`);
  }
  const value = input.command ?? input.file_path ?? input.path ?? input.pattern ?? input.url ?? input.query ?? input.task_id ?? input.shell_id ?? input.filter ?? input.symbol
    ?? input.skill ?? input.topic ?? input.name ?? input.id ?? input.description ?? input.prompt ?? input.search ?? input.action ?? '';
  return firstLine(value);
}

type DiffLine = { kind: 'add' | 'del' | 'ctx' | 'gap'; text: string };

export function diffLines(before: string, after: string, context = 3): DiffLine[] {
  const a = before ? before.split('\n') : [];
  const b = after.split('\n');
  let start = 0;
  while (start < a.length && start < b.length && a[start] === b[start]) start++;
  let endA = a.length, endB = b.length;
  while (endA > start && endB > start && a[endA - 1] === b[endB - 1]) { endA--; endB--; }
  const midA = a.slice(start, endA), midB = b.slice(start, endB);
  const line = (kind: DiffLine['kind']) => (text: string): DiffLine => ({ kind, text });
  const ops: DiffLine[] = a.slice(0, start).map(line('ctx'));
  const n = midA.length, m = midB.length;
  if (n * m > 1_000_000) ops.push(...midA.map(line('del')), ...midB.map(line('add')));
  else {
    const table = Array.from({ length: n + 1 }, () => new Uint32Array(m + 1));
    for (let i = n - 1; i >= 0; i--) for (let j = m - 1; j >= 0; j--) table[i][j] = midA[i] === midB[j] ? table[i + 1][j + 1] + 1 : Math.max(table[i + 1][j], table[i][j + 1]);
    let i = 0, j = 0;
    while (i < n && j < m) {
      if (midA[i] === midB[j]) { ops.push(line('ctx')(midA[i])); i++; j++; }
      else if (table[i + 1][j] >= table[i][j + 1]) ops.push(line('del')(midA[i++]));
      else ops.push(line('add')(midB[j++]));
    }
    while (i < n) ops.push(line('del')(midA[i++]));
    while (j < m) ops.push(line('add')(midB[j++]));
  }
  ops.push(...a.slice(endA).map(line('ctx')));
  const keep = ops.map(() => false);
  ops.forEach((op, index) => {
    if (op.kind !== 'ctx') for (let k = Math.max(0, index - context); k <= Math.min(ops.length - 1, index + context); k++) keep[k] = true;
  });
  const result: DiffLine[] = [];
  let skipped = 0;
  const flush = () => { if (skipped) result.push({ kind: 'gap', text: `${skipped} unchanged line${skipped === 1 ? '' : 's'}` }); skipped = 0; };
  ops.forEach((op, index) => { if (keep[index]) { flush(); result.push(op); } else skipped++; });
  flush();
  return result;
}

const diffPrefix: Record<DiffLine['kind'], string> = { add: '+ ', del: '- ', ctx: '  ', gap: '⋯ ' };

function EditDiff(props: { input: Json }) {
  const edits = () => Array.isArray(props.input.edits) ? props.input.edits : props.input.old_string !== undefined || props.input.new_string !== undefined ? [props.input] : props.input.content !== undefined ? [{ old_string: '', new_string: props.input.content }] : [];
  return <Show when={edits().length}><div class="diff"><For each={edits()}>{edit => <div class="diff-hunk">
    <For each={diffLines(String(edit.old_string ?? ''), String(edit.new_string ?? ''))}>{line => <div class={line.kind}>{diffPrefix[line.kind]}{line.text}</div>}</For>
  </div>}</For></div></Show>;
}

type Token = { text: string; kind?: 'comment' | 'string' | 'keyword' | 'number' | 'api' };
const jsToken = /(\/\/[^\n]*|\/\*[\s\S]*?\*\/)|(`(?:\\[\s\S]|[^\\`])*`|"(?:\\.|[^\\"\n])*"|'(?:\\.|[^\\'\n])*')|(?<![.\w$])(const|let|var|function|return|if|else|for|while|of|in|new|true|false|null|undefined|try|catch|finally|throw|break|continue|typeof)\b|\b(\d+(?:\.\d+)?)\b|\b(subagents|print|env)\b/g;

function highlight(code: string): Token[] {
  const tokens: Token[] = [];
  let last = 0;
  for (const match of code.matchAll(jsToken)) {
    const index = match.index ?? 0;
    if (index > last) tokens.push({ text: code.slice(last, index) });
    const kind = match[1] ? 'comment' : match[2] ? 'string' : match[3] ? 'keyword' : match[4] ? 'number' : 'api';
    tokens.push({ text: match[0], kind });
    last = index + match[0].length;
  }
  if (last < code.length) tokens.push({ text: code.slice(last) });
  return tokens;
}

function CodeBlock(props: { code: string; language?: 'javascript' | 'shell' | 'text' }) {
  const [copied, setCopied] = createSignal('');
  const tokens = createMemo(() => props.language === 'javascript' ? highlight(props.code) : [{ text: props.code }]);
  const copy = () => void navigator.clipboard.writeText(props.code).then(() => setCopied('Copied'), () => setCopied('Copy failed')).finally(() => setTimeout(() => setCopied(''), 1500));
  return <pre class="tool-code" classList={{ shell: props.language === 'shell' }}>
    <button type="button" class="copy-code" onClick={copy}>{copied() || 'Copy'}</button>
    <code><For each={tokens()}>{token => token.kind ? <span class={`tok-${token.kind}`}>{token.text}</span> : token.text}</For></code>
  </pre>;
}

function Section(props: { title: string; children: JSX.Element }) {
  return <section class="tool-section"><h4>{props.title}</h4>{props.children}</section>;
}

const flat = (value: Json) => Object.values(value).every(item => item === null || typeof item !== 'object' || (Array.isArray(item) && item.every(entry => entry === null || typeof entry !== 'object')));

function FieldValue(props: { value: unknown }) {
  return <Switch fallback={<pre class="tool-value">{JSON.stringify(props.value, null, 2)}</pre>}>
    <Match when={props.value === null || props.value === undefined}><span class="muted">none</span></Match>
    <Match when={typeof props.value === 'string' && (props.value.includes('\n') || props.value.length > 160)}><pre class="tool-value">{props.value as string}</pre></Match>
    <Match when={typeof props.value === 'string'}><span>{props.value as string}</span></Match>
    <Match when={typeof props.value === 'number' || typeof props.value === 'boolean'}><code>{String(props.value)}</code></Match>
    <Match when={Array.isArray(props.value) && props.value.every(item => item === null || typeof item !== 'object')}><span>{(props.value as unknown[]).map(String).join(', ') || '—'}</span></Match>
    <Match when={isObject(props.value) && flat(props.value)}><Fields value={props.value as Json} nested /></Match>
  </Switch>;
}

function Fields(props: { value: Json; nested?: boolean; omit?: string[] }) {
  const entries = () => Object.entries(props.value).filter(([key, value]) => !props.omit?.includes(key) && value !== undefined && value !== '');
  return <Show when={entries().length} fallback={<Show when={!props.nested}><p class="muted small-text">No parameters.</p></Show>}>
    <dl class="tool-fields" classList={{ nested: props.nested }}><For each={entries()}>{([key, value]) => <><dt>{key.replaceAll('_', ' ')}</dt><dd><FieldValue value={value} /></dd></>}</For></dl>
  </Show>;
}

function TodoList(props: { todos: Json[] }) {
  return <div class="tool-todos"><For each={props.todos}>{todo => <div class="todo" classList={{ completed: todo.status === 'completed', active: todo.status === 'in_progress' }}>
    <span>{todo.status === 'completed' ? '✓' : todo.status === 'in_progress' ? '●' : '○'}</span><span>{todo.status === 'in_progress' ? todo.active_form || todo.content : todo.content}</span>
  </div>}</For></div>;
}

function QuestionList(props: { questions: Json[] }) {
  return <div class="stack tool-questions"><For each={props.questions}>{question => <div>
    <strong>{question.question}</strong> <span class="muted small-text">{String(question.type ?? '').replaceAll('_', ' ')}</span>
    <Show when={question.description}><Markdown class="compact" text={String(question.description)} /></Show>
    <Show when={(question.choices ?? question.options)?.length}><ul class="tool-choices"><For each={question.choices ?? question.options}>{(choice: Json) => <li>{choice.label}<Show when={choice.description}><small class="muted"> — {choice.description}</small></Show></li>}</For></ul></Show>
  </div>}</For></div>;
}

function ToolInput(props: { name: string; input: Json; raw: string }) {
  const input = () => props.input;
  return <Switch fallback={<Fields value={input()} />}>
    <Match when={['edit', 'multiedit', 'write'].includes(props.name)}><Show when={input().file_path}><p class="tool-path"><Icon name="file" size={12} />{input().file_path}</p></Show><EditDiff input={input()} /></Match>
    <Match when={props.name === 'subagent_script' && typeof input().code === 'string'}><CodeBlock language="javascript" code={input().code} /></Match>
    <Match when={props.name === 'bash' && typeof input().command === 'string'}><CodeBlock language="shell" code={input().command} /><Fields value={input()} omit={['command']} nested /></Match>
    <Match when={props.name === 'jq' && typeof input().filter === 'string'}><CodeBlock code={input().filter} /><Fields value={input()} omit={['filter']} nested /></Match>
    <Match when={props.name === 'todos' && Array.isArray(input().todos)}><TodoList todos={input().todos} /></Match>
    <Match when={props.name === 'question' && Array.isArray(input().questions)}><QuestionList questions={input().questions} /></Match>
    <Match when={['exit_plan', 'complete_plan'].includes(props.name) && typeof (input().plan ?? input().summary) === 'string'}><div class="tool-markdown"><Markdown class="compact" text={input().plan ?? input().summary} /></div></Match>
    <Match when={!Object.keys(input()).length && props.raw.trim() && props.raw.trim() !== '{}'}><pre class="tool-value">{props.raw}</pre></Match>
  </Switch>;
}

type TaskView = Json & { id: string };

const isTask = (value: unknown): value is TaskView => isObject(value) && typeof value.id === 'string' && typeof value.type === 'string' && (isObject(value.state) || typeof value.status === 'string');
const isOutputResult = (value: unknown): value is Json & { task: TaskView } => isObject(value) && isTask(value.task) && 'output' in value;
const taskStatus = (task: TaskView) => String(task.state?.status ?? task.status ?? 'unknown');
const time = (value: unknown) => {
  if (typeof value !== 'string' || value.startsWith('0001-')) return undefined;
  const parsed = Date.parse(value);
  return Number.isFinite(parsed) ? parsed : undefined;
};

function duration(milliseconds: number) {
  const seconds = Math.max(0, Math.round(milliseconds / 1000));
  if (seconds < 60) return `${seconds}s`;
  if (seconds < 3600) return `${Math.floor(seconds / 60)}m ${seconds % 60}s`;
  return `${Math.floor(seconds / 3600)}h ${Math.floor(seconds / 60) % 60}m`;
}

function TaskCard(props: { task: TaskView; output?: Json; openTask?: (id: string) => void }) {
  const task = () => props.task;
  const status = () => taskStatus(task());
  const started = () => time(task().state?.started_at);
  const ended = () => time(task().state?.ended_at);
  const elapsed = () => started() ? `${ended() ? '' : 'running '}${duration((ended() ?? Date.now()) - started()!)}` : '';
  const usage = () => task().usage as Json | undefined;
  const error = () => task().state?.error_message || task().state?.lost_reason || '';
  const output = () => typeof props.output?.output === 'string' ? props.output.output as string : '';
  const finalOutput = () => output() || task().final_output || '';
  return <div class={`task-card ${status()}`}>
    <div class="task-card-head">
      <span class={`status-dot ${status()}`} />
      <strong>{task().agent_type || task().type}</strong>
      <code>{task().id}</code>
      <span class="pill" classList={{ good: status() === 'completed', bad: ['failed', 'lost'].includes(status()) }}>{status()}</span>
      <span class="spacer" />
      <Show when={elapsed()}><span class="muted">{elapsed()}</span></Show>
      <Show when={props.openTask}><button type="button" class="ghost small" onClick={() => props.openTask!(task().id)}><Icon name="external" size={12} />Inspect</button></Show>
    </div>
    <Show when={task().description || task().command}><p class="task-card-desc">{task().command ? `$ ${task().command}` : task().description}</p></Show>
    <div class="task-card-meta">
      <Show when={task().continuation_of}><span>continues <code>{task().continuation_of}</code></span></Show>
      <Show when={usage() && (usage()!.prompt_tokens || usage()!.completion_tokens)}><span>{compact(usage()!.prompt_tokens ?? 0)} in · {compact(usage()!.completion_tokens ?? 0)} out</span></Show>
      <Show when={usage()?.tool_use_count}><span>{usage()!.tool_use_count} tool calls</span></Show>
      <Show when={usage()?.cost}><span>${Number(usage()!.cost).toFixed(3)}</span></Show>
      <Show when={task().state?.exit_code !== undefined && task().state?.exit_code !== null}><span>exit {task().state.exit_code}</span></Show>
      <Show when={props.output?.output_truncated}><span>output truncated</span></Show>
    </div>
    <Show when={error()}><p class="tool-error">{error()}</p></Show>
    <Show when={finalOutput()}>
      <details class="task-card-output" open={Boolean(output())}>
        <summary>{output() ? 'Output' : 'Final output'}</summary>
        <Show when={task().type === 'shell'} fallback={<Markdown class="compact" text={finalOutput()} />}><pre class="tool-value">{finalOutput()}</pre></Show>
      </details>
    </Show>
  </div>;
}

function ValueView(props: { value: unknown; openTask?: (id: string) => void }) {
  return <Switch fallback={<pre class="tool-value">{JSON.stringify(props.value, null, 2)}</pre>}>
    <Match when={isOutputResult(props.value)}><TaskCard task={(props.value as Json).task} output={props.value as Json} openTask={props.openTask} /></Match>
    <Match when={isTask(props.value)}><TaskCard task={props.value as TaskView} openTask={props.openTask} /></Match>
    <Match when={Array.isArray(props.value) && props.value.length && props.value.every(item => isTask(item) || isOutputResult(item))}>
      <For each={props.value as unknown[]}>{item => <ValueView value={item} openTask={props.openTask} />}</For>
    </Match>
    <Match when={typeof props.value === 'string'}><pre class="tool-value">{props.value as string}</pre></Match>
    <Match when={isObject(props.value) && flat(props.value)}><Fields value={props.value as Json} nested /></Match>
    <Match when={Array.isArray(props.value) && props.value.every(item => isObject(item) && flat(item))}>
      <div class="stack tool-records"><For each={props.value as Json[]}>{item => <Fields value={item} nested />}</For></div>
    </Match>
  </Switch>;
}

function ScriptResult(props: { content: string; openTask?: (id: string) => void }) {
  const parsed = createMemo(() => {
    const split = props.content.indexOf('\n');
    const head = split < 0 ? props.content : props.content.slice(0, split);
    const value = parseJSON(head);
    if (!isObject(value)) return undefined;
    return { value, error: split < 0 ? '' : props.content.slice(split + 1).trim() };
  });
  const taskIDs = () => new Set((parsed()?.value.tasks ?? []).filter(isTask).map((task: TaskView) => task.id));
  const returnedTasks = () => {
    const result = parsed()?.value.result;
    const items = Array.isArray(result) ? result : [result];
    return items.length > 0 && items.every(item => isTask(item) && taskIDs().has(item.id));
  };
  return <Show when={parsed()} fallback={<pre class="tool-output error">{props.content}</pre>}>{value => <div class="tool-script-result">
    <Show when={value().error}><p class="tool-error">{value().error}</p></Show>
    <Show when={value().value.tasks?.length}><Section title="Tasks"><ValueView value={value().value.tasks} openTask={props.openTask} /></Section></Show>
    <Show when={value().value.output?.length}><Section title="Printed"><For each={value().value.output}>{item => <ValueView value={item} openTask={props.openTask} />}</For></Section></Show>
    <Show when={value().value.result !== null && value().value.result !== undefined}>
      <Section title="Returned"><Show when={!returnedTasks()} fallback={<p class="muted small-text">Returned the tasks listed above.</p>}><ValueView value={value().value.result} openTask={props.openTask} /></Show></Section>
    </Show>
    <Show when={!value().error && !value().value.tasks?.length && !value().value.output?.length && (value().value.result === null || value().value.result === undefined)}><p class="muted small-text">Script finished without output.</p></Show>
  </div>}</Show>;
}

function ToolOutput(props: { name: string; content: string; error: boolean; openTask?: (id: string) => void }) {
  const json = createMemo(() => {
    const trimmed = props.content.trim();
    return /^[[{]/.test(trimmed) ? parseJSON(trimmed) : undefined;
  });
  return <Switch fallback={<pre class="tool-output" classList={{ error: props.error }}>{props.content}</pre>}>
    <Match when={props.name === 'subagent_script'}><ScriptResult content={props.content} openTask={props.openTask} /></Match>
    <Match when={taskResults.has(props.name) && json() !== undefined}><div class="tool-output-view"><ValueView value={json()} openTask={props.openTask} /></div></Match>
    <Match when={!props.error && markdownResults.has(props.name)}><div class="tool-markdown"><Markdown class="compact" text={props.content} /></div></Match>
    <Match when={json() !== undefined && typeof json() === 'object'}><pre class="tool-output" classList={{ error: props.error }}>{JSON.stringify(json(), null, 2)}</pre></Match>
  </Switch>;
}

export function ToolCard(props: { call: Part; result?: Part; searchMatch?: boolean; showOutput?: boolean; openTask?: (id: string) => void }) {
  const [open, setOpen] = createSignal(false);
  createEffect(() => { if (props.searchMatch) setOpen(true); });
  const [raw, setRaw] = createSignal(false);
  const input = createMemo(() => parseInput(props.call.data.input ?? ''));
  const name = () => props.call.data.name as string;
  const taskID = createMemo(() => {
    const metadata = parseInput(props.result?.data.metadata ?? '');
    const id = metadata.task_id ?? metadata.shell_id;
    return typeof id === 'string' && id ? id : undefined;
  });
  const status = () => props.result ? props.result.data.is_error ? 'failed' : 'done' : props.call.data.finished ? 'running' : 'preparing';
  const summary = createMemo(() => toolSummary(name(), input()));
  return <div class={`tool ${status()}`} data-tool={name()}>
    <button class="tool-head" aria-expanded={open()} onClick={() => setOpen(!open())}>
      <span class={`tool-state ${status()}`} aria-label={status()} />
      <span class="tool-name" title={name()}>{toolLabels[name()] ?? name()}</span>
      <code class="tool-summary" title={summary()}>{summary()}</code>
      <Icon name={open() ? 'down' : 'right'} size={13} />
    </button>
    <Show when={open()}><div class="tool-body">
      <div class="tool-body-actions"><button type="button" class="ghost small" aria-pressed={raw()} onClick={() => setRaw(!raw())}>{raw() ? 'Formatted' : 'Raw'}</button></div>
      <Show when={!raw()} fallback={<pre class="tool-input">{JSON.stringify(input(), null, 2) || props.call.data.input}</pre>}><ToolInput name={name()} input={input()} raw={String(props.call.data.input ?? '')} /></Show>
      <Show when={props.showOutput !== false && props.result}>{result => <>
        <Show when={result().data.data && String(result().data.mime_type ?? '').startsWith('image/')}><img class="inline-image" src={`data:${result().data.mime_type};base64,${result().data.data}`} alt={`${name()} result`} loading="lazy" /></Show>
        <Show when={result().data.content}><Show when={!raw()} fallback={<pre class="tool-output" classList={{ error: result().data.is_error }}>{result().data.content}</pre>}>
          <ToolOutput name={name()} content={String(result().data.content)} error={Boolean(result().data.is_error)} openTask={props.openTask} />
        </Show></Show>
        <Show when={taskID() && props.openTask}><button class="ghost small" onClick={() => props.openTask!(taskID()!)}><Icon name="external" size={13} />Inspect task</button></Show>
      </>}</Show>
    </div></Show>
  </div>;
}
