import { createEffect, createSignal, For, on, onCleanup, onMount, Show } from 'solid-js';
import type { CruxState } from './state.ts';
import { errorText, Row } from './ui.tsx';

// Discard late results when an editor changes scope or the workspace detaches.
export function editorRequests(client: CruxState) {
  const [busy, setBusy] = createSignal(false);
  const [error, setError] = createSignal('');
  let generation = 0;
  let controller: AbortController | undefined;
  onCleanup(() => { generation++; controller?.abort(); });
  async function run<T>(work: (signal: AbortSignal) => Promise<T>, apply: (result: T) => void) {
    const id = ++generation;
    controller?.abort();
    controller = new AbortController();
    const workspace = client.api.workspace?.id;
    const connection = client.api.connection;
    const current = () => generation === id && workspace === client.api.workspace?.id && connection === client.api.connection;
    setError(''); setBusy(true);
    try {
      const value = await work(controller.signal);
      if (current()) apply(value);
    } catch (reason) { if (current()) setError(errorText(reason)); }
    finally { if (current()) setBusy(false); }
  }
  return { run, busy, error };
}

type AgentFile = { scope: string; file: string; revision: string; content: string; problem?: string; overridden?: boolean; description: string; model: string };

export function AgentFiles(props: { client: CruxState; revision: number }) {
  const { client } = props;
  const { run, busy, error } = editorRequests(client);
  const [files, setFiles] = createSignal<AgentFile[]>([]);
  const [selected, select] = createSignal<AgentFile>();
  const [content, setContent] = createSignal('');
  const dirty = () => selected() && content() !== selected()?.content;
  function choose(file?: AgentFile) { select(file); setContent(file?.content ?? ''); }
  function load(edit?: AgentFile) {
    void run(signal => client.api.request<AgentFile[]>(client.api.route('/agent/definitions/files'), 'POST', edit ? {
      edit: { file: edit.file, scope: edit.scope, revision: edit.revision, content: content() },
    } : {}, edit ? undefined : signal), result => {
      setFiles(result ?? []);
      if (edit || !dirty()) choose(result?.find(item => item.file === selected()?.file && item.scope === selected()?.scope));
      if (edit) client.toast('Agent definition saved.', 'success');
    });
  }
  createEffect(on(() => [client.state.workspace?.id, client.state.workspace?.connection_name], () => { choose(); setFiles([]); }));
  createEffect(on(() => [client.state.workspace?.id, client.state.workspace?.connection_name, props.revision], () => load()));
  return <div class="stack">
    <div class="actions"><strong>Existing definitions</strong><button disabled={busy()} onClick={() => load()}>Reload</button></div>
    <Show when={error()}><p class="form-error" role="alert">{error()}</p></Show>
    <div class="list"><For each={files()} fallback={<p class="muted">{busy() ? 'Loading definitions…' : 'No definitions loaded.'}</p>}>{file =>
      <button class="list-item" disabled={busy()} aria-pressed={selected() === file} onClick={() => { if (!dirty() || confirm('Discard unsaved definition changes?')) choose(file); }}>
        <span><strong>{file.scope} · {file.file}{file.overridden ? ' · overridden' : ''}</strong><small>{file.problem || `${file.model} · ${file.description}`}</small></span>
      </button>}
    </For></div>
    <Show when={selected()}>{file => <>
      <label class="field"><span>{file().scope} · {file().file}</span><textarea rows={16} spellcheck={false} disabled={busy()} value={content()} onInput={e => setContent(e.currentTarget.value)} /></label>
      <small class="muted">The header sets the name, delegation description, provider/model and allowed tools. The Markdown below it supplies the agent’s instructions.</small>
      <div class="actions"><button disabled={busy()} onClick={() => choose()}>Cancel</button><button class="primary" disabled={busy() || !dirty()} onClick={() => load(file())}>Save definition</button></div>
    </>}</Show>
  </div>;
}

type Topic = { file: string; name: string; description: string; type: string; content?: string; pinned?: boolean; excluded?: boolean; applies_to?: string[] };
type Overview = {
  entries: Topic[]; slots?: number;
  conflicts: { id: string; summary: string; suggestion?: string; files: string[] }[];
  history: { id: string; time: string; source: string; changes: { file: string; action: string; before?: string; after?: string }[] }[];
};

export function MemorySettings(props: { client: CruxState }) {
  const { client } = props;
  const { run, busy, error } = editorRequests(client);
  const [scope, setScope] = createSignal('user');
  const [page, setPage] = createSignal('Topics');
  const [data, setData] = createSignal<Overview>();
  const [draft, edit] = createSignal<Topic>();
  const [filter, setFilter] = createSignal('');
  const other = () => scope() === 'user' ? 'project' : 'user';
  function refresh() {
    void run(signal => client.api.request<Overview>(client.api.route(`/memory?scope=${scope()}`), 'GET', undefined, signal), value => setData(value));
  }
  createEffect(on(() => [client.state.workspace?.id, client.state.workspace?.connection_name, scope()], () => {
    setData(undefined); edit(undefined); setFilter(''); refresh();
  }));
  function change(action: string, args: Record<string, unknown>, question?: string) {
    if (question && !confirm(question)) return;
    void run(() => client.api.request(client.api.route('/memory'), 'POST', { scope: scope(), action, ...args }), () => {
      edit(undefined); setData(undefined); refresh();
    });
  }
  function open(file: string) {
    void run(signal => client.api.request<Topic>(client.api.route(`/memory/topic?${new URLSearchParams({ scope: scope(), file })}`), 'GET', undefined, signal), value => edit(value));
  }
  const topics = () => data()?.entries?.filter(t => `${t.name} ${t.description} ${t.file}`.toLowerCase().includes(filter().toLowerCase()));
  return <div class="settings-section stack">
    <div class="section-head"><div><h2>Memory</h2><p>Manage topics, conflicts and previous changes for the selected scope.</p></div><button disabled={busy() || !!draft()} onClick={refresh}>Reload</button></div>
    <div class="actions"><For each={['User', 'Project', 'Conflicts', 'History']}>{tab => <button disabled={busy() || !!draft()} aria-pressed={page() === 'Topics' ? scope() === tab.toLowerCase() : page() === tab} onClick={() => {
      if (tab === 'User' || tab === 'Project') { setScope(tab.toLowerCase()); setPage('Topics'); } else setPage(tab);
    }}>{tab}</button>}</For>
      <Show when={page() !== 'Topics'}><select aria-label="Memory scope" disabled={busy()} value={scope()} onChange={e => setScope(e.currentTarget.value)}><option value="user">User</option><option value="project">Project</option></select></Show>
    </div>
    <Show when={error()}><p role="alert" class="form-error">{error()}</p></Show>
    <Show when={busy()}><p role="status">Loading…</p></Show>
    <Show when={data() && page() === 'Topics'}>
      <Show when={draft()} fallback={<>
        <div class="actions"><input type="search" aria-label="Filter memories" placeholder="Filter memories" value={filter()} onInput={e => setFilter(e.currentTarget.value)} /><span>{data()?.entries?.length ?? 0}{data()?.slots ? ` / ${data()?.slots}` : ''}</span><button disabled={busy()} onClick={() => edit({ file: '', name: '', description: '', type: 'feedback' })}>New memory</button></div>
        <For each={topics()} fallback={<p>No matching topics.</p>}>{topic => <Row title={`${topic.pinned ? 'Pinned · ' : ''}${topic.name}`} detail={`${topic.file} · ${topic.description}${topic.excluded ? ' · excluded here' : ''}`}>
          <button disabled={busy()} onClick={() => open(topic.file)}>Edit</button>
          <button disabled={busy()} onClick={() => change('pin', { file: topic.file, pinned: !topic.pinned })}>{topic.pinned ? 'Unpin' : 'Pin'}</button>
          <button disabled={busy()} onClick={() => change('move', { file: topic.file, to_scope: other() }, `Move ${topic.file} to ${other()} memory?`)}>Move to {other()}</button>
          <button disabled={busy()} onClick={() => change('remove', { file: topic.file }, `Delete ${topic.file}?`)}>Delete</button>
        </Row>}</For>
      </>}>{topic => <form class="stack" onSubmit={e => {
        e.preventDefault();
        const fields = new FormData(e.currentTarget);
        const entry = Object.fromEntries(fields);
        if (scope() === 'user') Object.assign(entry, { applies_to: String(fields.get('applies_to')).split('\n').map(v => v.trim()).filter(Boolean) });
        const exists = !topic().file && data()?.entries?.some(t => t.file === String(entry.file).trim().replace(/(?:\.md)?$/, '.md'));
        change('save', { entry }, exists ? 'Replace the existing topic?' : undefined);
      }}>
        <label class="field">File<input required name="file" readonly={!!topic().file} value={topic().file} placeholder="topic.md" /></label>
        <label class="field">Name<input required name="name" value={topic().name} /></label>
        <label class="field">Description<input required name="description" value={topic().description} /></label>
        <label class="field">Type<select name="type" value={topic().type}><option value="feedback">Feedback</option><option value="user">User</option><option value="project">Project</option><option value="reference">Reference</option></select></label>
        <Show when={scope() === 'user'}><label class="field">Applies to (one workspace pattern per line)<textarea name="applies_to" value={topic().applies_to?.join('\n') ?? ''} /></label></Show>
        <label class="field">Content<textarea required name="content" rows={10} value={topic().content ?? ''} /></label>
        <div class="actions"><button type="button" disabled={busy()} onClick={() => edit(undefined)}>Cancel</button><button class="primary" disabled={busy()}>Save memory</button></div>
      </form>}</Show>
    </Show>
    <Show when={data() && page() === 'Conflicts'}><For each={data()?.conflicts} fallback={<p>No conflicts.</p>}>{c => <section class="card stack"><strong>{c.summary}</strong><p>{c.suggestion}</p>
      <div class="actions"><For each={c.files}>{file => <button disabled={busy()} onClick={() => change('resolve', { conflict_id: c.id, keep: file }, `Keep ${file} and delete the other conflicting topics: ${c.files.filter(f => f !== file).join(', ')}?`)}>Keep {file}</button>}</For><button disabled={busy()} onClick={() => change('resolve', { conflict_id: c.id })}>Dismiss without changes</button></div>
    </section>}</For></Show>
    <Show when={data() && page() === 'History'}><For each={data()?.history} fallback={<p>No changes.</p>}>{record => <For each={record.changes}>{item => <details class="card"><summary>{new Date(record.time).toLocaleString()} · {record.source} · {item.action} · {item.file}</summary><h3>Before</h3><pre>{item.before}</pre><h3>After</h3><pre>{item.after}</pre><button disabled={busy()} onClick={() => change('revert', { journal_id: record.id, file: item.file }, `Revert the change to ${item.file}?`)}>Revert change</button></details>}</For>}</For></Show>
  </div>;
}

export function RemoteServers(props: { client: CruxState; close: () => void }) {
  const { client } = props;
  const { busy, error, run } = editorRequests(client);
  const [servers, setServers] = createSignal<{ name: string; address: string }[]>([]);
  const [renaming, setRenaming] = createSignal('');
  const [name, setName] = createSignal('');
  const [path, setPath] = createSignal('');
  const [listing, setListing] = createSignal<{ parent?: string; roots: string[]; path: string; entries: { directory: boolean; path: string }[] }>();
  function load() { void run(signal => client.api.request<ReturnType<typeof servers>>('/ui/connections', 'GET', undefined, signal), value => setServers(value ?? [])); }
  onMount(load);
  function browse(server: string, directory: string) {
    setName(server); setListing(undefined); setPath(directory);
    void run(signal => client.api.request<NonNullable<ReturnType<typeof listing>>>(`/ui/connections/${encodeURIComponent(server)}/browser?${new URLSearchParams({ path: directory })}`, 'GET', undefined, signal), value => { setListing(value); setPath(value.path); });
  }
  return <div class="settings-section stack">
    <div class="section-head"><div><h2>Remote Servers</h2><p>Saved connections on this client.</p></div><button disabled={busy()} onClick={load}>Reload</button></div>
    <Show when={error()}><p role="alert" class="form-error">{error()}</p></Show>
    <form class="inline-form" onSubmit={e => {
      e.preventDefault();
      const form = e.currentTarget;
      const fields = new FormData(form);
      void run(() => client.api.request('/ui/settings/server', 'POST', { action: 'pair', name: fields.get('name'), code: fields.get('code') }), () => { form.reset(); load(); });
    }}><input name="name" aria-label="Connection name" required placeholder="Connection name" /><input name="code" aria-label="Setup code" required type="password" autocomplete="off" placeholder="One-time setup code" /><button disabled={busy()}>Pair server</button></form>
    <For each={servers()} fallback={<p class="muted">{busy() ? 'Loading…' : 'No saved connections.'}</p>}>{server => <Row title={server.name} detail={server.address}>
      <button disabled={busy()} onClick={() => browse(server.name, '')}>Browse</button>
      <Show when={renaming() === server.name} fallback={<button disabled={busy() || client.api.connection === server.name} onClick={() => setRenaming(server.name)}>Rename</button>}>
        <form class="inline-form" onSubmit={e => {
          e.preventDefault();
          const newName = String(new FormData(e.currentTarget).get('newName')).trim();
          if (newName && newName !== server.name) void run(() => client.api.request('/ui/settings/server', 'POST', { action: 'rename', name: server.name, newName }), () => { setRenaming(''); setName(''); setListing(undefined); load(); });
        }}>
          <input required name="newName" aria-label="New connection name" value={server.name} />
          <button disabled={busy()}>Save</button><button type="button" disabled={busy()} onClick={() => setRenaming('')}>Cancel</button>
        </form>
      </Show>
      <button disabled={busy() || client.api.connection === server.name} onClick={() => {
        if (confirm(`Remove saved connection ${server.name}?`)) void run(() => client.api.request(`/ui/connections/${encodeURIComponent(server.name)}`, 'DELETE'), () => { setName(''); setListing(undefined); load(); });
      }}>Remove</button>
    </Row>}</For>
    <Show when={name()}><form class="inline-form" onSubmit={e => { e.preventDefault(); void client.attempt(async () => { await client.switchWorkspace(path().trim(), undefined, name()); props.close(); }); }}>
      <strong>{name()}</strong><input required aria-label="Remote directory" value={path()} onInput={e => setPath(e.currentTarget.value)} /><button disabled={busy() || client.state.loading || !path().trim()}>Open workspace</button>
    </form></Show>
    <Show when={listing()}>{dir => <div class="list"><Show when={dir().parent}><button disabled={busy()} onClick={() => browse(name(), dir().parent!)}>Parent directory</button></Show><For each={[...new Set([...(dir().roots ?? []), ...(dir().entries ?? []).filter(item => item.directory).map(item => item.path)])]}>{item => <button class="list-item" disabled={busy()} onClick={() => browse(name(), item)}>{item}</button>}</For></div>}</Show>
  </div>;
}
