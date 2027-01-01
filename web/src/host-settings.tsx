import { createSignal, For, onCleanup, onMount, Show } from 'solid-js';
import type { CruxState } from './state.ts';
import { editorRequests } from './settings-editors.tsx';
import { errorText, Row } from './ui.tsx';

type Service = { installed: boolean; active: boolean; detail: string; local: string; host: string; logs: string };
type Clients = { interfaces: { Interface: string; IP: string }[]; clients: { name: string; fingerprint: string; revoked_at?: string }[] };

export function HostSettings(props: { client: CruxState; pairing: boolean }) {
  const { client, pairing } = props;
  const { run, error, busy } = editorRequests(client);
  const [service, setService] = createSignal<Service>();
  const [clients, setClients] = createSignal<Clients>();
  const [code, setCode] = createSignal('');
  const [notice, setNotice] = createSignal('');
  const [failure, setFailure] = createSignal('');
  const [pending, setPending] = createSignal(false);
  let enrollment: AbortController | undefined;
  onCleanup(() => enrollment?.abort());
  function refresh() {
    if (pairing) void run(signal => client.api.request<Clients>('/ui/settings/server', 'POST', { action: 'clients' }, signal), value => setClients(value));
    else void run(signal => client.api.request<Service>('/ui/settings/server', 'POST', { action: 'status' }, signal), value => setService(value));
  }
  onMount(refresh);
  function change(action: string, fields = {}) {
    if (!confirm(`Confirm ${action} on this machine?`)) return;
    void run(() => client.api.request('/ui/settings/server', 'POST', { action, ...fields }), refresh);
  }
  async function enroll(fields: FormData) {
    const controller = new AbortController();
    enrollment = controller;
    setFailure(''); setNotice(''); setPending(true);
    try {
      const response = await fetch('/ui/settings/enroll', { method: 'POST', signal: controller.signal, headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ ip: fields.get('ip'), port: Number(fields.get('port')) }) });
      if (!response.ok || !response.body) throw new Error(await response.text());
      const stream = response.body.pipeThrough(new TextDecoderStream()).getReader();
      let buffer = '';
      for (;;) {
        const part = await stream.read();
        if (part.done) throw new Error('Enrollment closed before confirmation.');
        buffer += part.value;
        const lines = buffer.split('\n');
        buffer = lines.pop()!;
        for (const line of lines) {
          const result = JSON.parse(line);
          if (result.error) throw new Error(result.error);
          if (result.code) setCode(result.code);
          if (result.name) { setNotice(`Paired ${result.name}`); refresh(); return; }
        }
      }
    } catch (err) { if (!controller.signal.aborted) setFailure(errorText(err)); }
    finally { setPending(false); setCode(''); }
  }
  return <div class="settings-section stack">
    <div class="section-head"><div><h2>{pairing ? 'Pair Clients' : 'Local Daemon'}</h2><p>Manage this machine, not the connected workspace.</p></div><button disabled={busy()} onClick={refresh}>Refresh</button></div>
    <Show when={error() || failure()}><p class="form-error" role="alert">{error() || failure()}</p></Show>
    <Show when={service()}>{status => <>
      <Row title="Local endpoint" detail={status().local} />
      <Row title="Remote server service" detail={status().detail}>{status().installed ? status().active ? 'Running' : 'Stopped' : 'Not installed'}</Row>
      <Show when={status().installed} fallback={<form class="inline-form" onSubmit={e => { e.preventDefault(); change('install', { host: new FormData(e.currentTarget).get('host') }); }}><input name="host" required placeholder="tcp://host:9090" aria-label="Server address" /><button disabled={busy()}>Install service</button></form>}>
        <div class="actions"><code>{status().host}</code><For each={[status().active ? 'stop' : 'start', 'restart', 'uninstall']}>{action => <button disabled={busy()} onClick={() => change(action)}>{action}</button>}</For></div>
        <Show when={status().logs}><h3>Recent service logs</h3><pre>{status().logs}</pre></Show>
      </Show>
    </>}</Show>
    <Show when={clients()}>{data => <>
      <form class="inline-form" onSubmit={e => { e.preventDefault(); void enroll(new FormData(e.currentTarget)); }}>
        <select name="ip" required disabled={pending()} aria-label="Advertise interface"><For each={data().interfaces}>{item => <option value={item.IP}>{item.Interface} · {item.IP}</option>}</For></select>
        <input name="port" required disabled={pending()} type="number" min="1" max="65535" value="9090" aria-label="Service port" />
        <Show when={pending()} fallback={<button disabled={busy() || !data().interfaces?.length}>Generate one-time code</button>}><button type="button" onClick={() => enrollment?.abort()}>Cancel pairing</button></Show>
      </form>
      <Show when={code()}><label class="field">One-time setup code · expires in 10 minutes<textarea readonly value={code()} onClick={e => e.currentTarget.select()} /></label></Show>
      <p role="status">{notice()}</p><h3>Authorized clients</h3>
      <For each={data().clients} fallback={<p>No clients.</p>}>{item => <Row title={item.name} detail={item.fingerprint}><button disabled={busy() || !!item.revoked_at} onClick={() => change('revoke', { name: item.name })}>{item.revoked_at ? 'Revoked' : `Revoke ${item.name}`}</button></Row>}</For>
    </>}</Show>
  </div>;
}

type Plugin = { id: string; provider_id: string; name: string; digest: string; state: string; plugin_type: string };
type Catalog = { installed: Plugin[]; protocols: string[]; templates: { ID: string; Name: string; Summary: string; ProtocolLabel: string; Endpoint: string; AuthHint: string }[] };
type Draft = { request: Record<string, unknown>; original: Record<string, string> };

export function ProviderStudio(props: { client: CruxState; accounts: () => void; models: () => void }) {
  const { client } = props;
  const { run, busy, error } = editorRequests(client);
  const [catalog, setCatalog] = createSignal<Catalog>();
  const [tab, setTab] = createSignal('Installed');
  const [filter, setFilter] = createSignal('');
  const [oauth, setOAuth] = createSignal(false);
  const [draft, setDraft] = createSignal<Draft>();
  const [report, setReport] = createSignal<{ valid: boolean; digest?: string; diagnostics?: unknown }>();
  const [file, setFile] = createSignal('manifest.json');
  const [changes, setChanges] = createSignal<Record<string, string>>({});
  const request = <T,>(action: string, fields = {}, signal?: AbortSignal) => client.api.request<T>('/ui/settings/studio', 'POST', { action, workspace: client.api.connection ? '' : client.api.workspace?.id, ...fields }, signal);
  function load() { void run(signal => request<Catalog>('catalog', {}, signal), value => setCatalog(value)); }
  onMount(load);
  function publish(action: string, fields: object, question: string) {
    if (!confirm(question)) return;
    void run(async () => {
      await request(action, fields);
      if (client.api.connection) await client.api.request(client.api.route('/config/reload'), 'POST', {});
      await client.refreshWorkspace();
    }, () => { setDraft(undefined); setTab('Installed'); setFilter(''); load(); client.toast('Provider catalog updated.', 'success'); });
  }
  function open(fields: Record<string, unknown>) {
    void run(signal => request<Record<string, string>>('draft', fields, signal), original => {
      setDraft({ request: fields, original }); setChanges({}); setFile('manifest.json');
    });
  }
  function build(fields: FormData) {
    const spec = {
      ...Object.fromEntries(fields), ModelIDs: String(fields.get('ModelIDs')).split(/[,\n]/).map(v => v.trim()).filter(Boolean),
      ContextWindow: Number(fields.get('ContextWindow')), MaxTokens: Number(fields.get('MaxTokens')), RequireAPIKey: fields.has('RequireAPIKey'),
      OAuth: oauth() ? { ClientID: fields.get('ClientID'), AuthorizeURL: fields.get('AuthorizeURL'), TokenURL: fields.get('TokenURL'), Scopes: fields.get('Scopes') } : undefined,
    };
    open({ spec: Object.fromEntries(Object.entries(spec).filter(([key]) => !['ClientID', 'AuthorizeURL', 'TokenURL', 'Scopes'].includes(key))) });
  }
  const matches = (text: string) => text.toLowerCase().includes(filter().toLowerCase());
  return <div class="settings-section stack">
    <div class="section-head"><div><h2>Provider Studio</h2><p>Manage declarative provider bundles on this client.</p></div><button disabled={busy()} onClick={load}>Refresh</button></div>
    <div class="actions"><For each={['Installed', 'Quick Setup', 'Custom Builder', 'Import Bundle']}>{label => <button aria-pressed={tab() === label} disabled={busy() || !!draft()} onClick={() => { setTab(label); setFilter(''); setReport(undefined); }}>{label}</button>}</For></div>
    <Show when={error()}><p role="alert" class="form-error">{error()}</p></Show>
    <Show when={draft()}>{value => <>
      <h3>Advanced bundle editor</h3>
      <select aria-label="Bundle file" value={file()} onChange={e => setFile(e.currentTarget.value)}><For each={Object.keys(value().original)}>{path => <option value={path}>{path}</option>}</For></select>
      <textarea aria-label="Bundle contents" rows={20} spellcheck={false} disabled={busy()} value={changes()[file()] ?? value().original[file()]} onInput={e => setChanges({ ...changes(), [file()]: e.currentTarget.value })} />
      <div class="actions"><button disabled={busy()} onClick={() => setDraft(undefined)}>Cancel</button><button class="primary" disabled={busy()} onClick={() => publish('publish', { ...value().request, files: changes() }, 'Validate, trust and install this provider bundle?')}>Validate and install</button></div>
    </>}</Show>
    <Show when={!draft() && ['Installed', 'Quick Setup'].includes(tab())}><input type="search" placeholder="Filter providers" aria-label="Filter providers" value={filter()} onInput={e => setFilter(e.currentTarget.value)} /></Show>
    <Show when={!draft() && tab() === 'Installed'}>
      <div class="actions"><button onClick={props.accounts}>Accounts and authentication</button><button onClick={props.models}>Select model</button></div>
      <For each={catalog()?.installed?.filter(p => p.provider_id && matches(`${p.name} ${p.provider_id}`))} fallback={<p>No matching plugin providers.</p>}>{plugin => {
        const fields = { id: plugin.id, provider: plugin.provider_id, digest: plugin.digest };
        return <Row title={plugin.name || plugin.provider_id} detail={`${plugin.provider_id} · ${plugin.plugin_type} · ${plugin.state}`}>
          <button disabled={busy()} onClick={() => open(fields)}>Edit bundle</button>
          <button disabled={busy() || !!client.api.connection} onClick={() => publish('remove', fields, `Remove ${plugin.id} but retain settings and accounts?`)}>Remove</button>
          <button disabled={busy() || !!client.api.connection} onClick={() => publish('purge', fields, `Purge ${plugin.id}, its credentials and model settings?`)}>Purge</button>
        </Row>;
      }}</For>
    </Show>
    <Show when={!draft() && tab() === 'Quick Setup'}><For each={catalog()?.templates.filter(t => matches(`${t.Name} ${t.ID} ${t.Summary}`))}>{t => <Row title={t.Name} detail={[t.Summary, t.ProtocolLabel, t.Endpoint, t.AuthHint].filter(Boolean).join(' · ')}><button disabled={busy()} onClick={() => publish('template', { id: t.ID }, `Install and trust ${t.Name}?`)}>Install</button></Row>}</For></Show>
    <Show when={tab() === 'Custom Builder'}><form hidden={!!draft()} onSubmit={e => { e.preventDefault(); build(new FormData(e.currentTarget)); }}><div class="stack">
      <label class="field">Protocol<select required name="Protocol"><For each={catalog()?.protocols}>{protocol => <option>{protocol}</option>}</For></select></label>
      <For each={['Name', 'ProviderID', 'BaseURL', 'EnvVar', 'BrandShort', 'BrandColor']}>{key => <label class="field">{key}<input name={key} required={key === 'Name' || key === 'BaseURL'} /></label>}</For>
      <label class="field">Model IDs<textarea name="ModelIDs" placeholder="One per line" /></label>
      <label class="field">Context window<input type="number" name="ContextWindow" min="0" /></label><label class="field">Maximum output tokens<input type="number" name="MaxTokens" min="0" /></label>
      <label class="check"><input type="checkbox" name="RequireAPIKey" checked />Require API key</label>
      <label class="check"><input type="checkbox" checked={oauth()} onChange={e => setOAuth(e.currentTarget.checked)} />Configure OAuth</label>
      <Show when={oauth()}><For each={['ClientID', 'AuthorizeURL', 'TokenURL', 'Scopes']}>{key => <label class="field">{key}<input required name={key} /></label>}</For></Show>
      <button disabled={busy()}>Review advanced configuration</button>
    </div></form></Show>
    <Show when={tab() === 'Import Bundle'}><form class="stack" onSubmit={e => {
      e.preventDefault(); const fields = Object.fromEntries(new FormData(e.currentTarget));
      if (e.submitter?.getAttribute('value') === 'diagnose') void run(signal => request<NonNullable<ReturnType<typeof report>>>('diagnose', fields, signal), value => setReport(value));
      else publish('import', fields, `Install and trust the bundle from ${fields.source}?`);
    }}><label class="field">Local path or HTTPS Git URL<input required name="source" onInput={() => setReport(undefined)} /></label><label class="field">Git ref<input name="ref" /></label><label class="field">Expected digest<input name="digest" value={report()?.digest ?? ''} /></label>
      <Show when={report()}><pre>{JSON.stringify(report(), null, 2)}</pre></Show><div class="actions"><button disabled={busy()} value="diagnose">Diagnose source</button><button disabled={busy()} value="install">Import bundle</button></div>
    </form></Show>
  </div>;
}
