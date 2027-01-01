import { createEffect, createMemo, createSignal, For, type JSX, on, onCleanup, Show } from 'solid-js';
import { PathTranslation } from './privacy.tsx';
import { HostSettings, ProviderStudio } from './host-settings.tsx';
import { MemorySettings, AgentFiles, RemoteServers } from './settings-editors.tsx';
import type { CruxState } from './state.ts';
import { UpdatePreferences, type Updates } from './updates.tsx';
import type { Models, Provider, RuntimeControl } from './types.ts';
import { ModelPopover } from './models.tsx';
import { ProvidersSettings } from './providers.tsx';
import { IndexSettings, IntegrationsSettings } from './integrations.tsx';
import { Markdown } from './conversation.tsx';
import { readStored, writeStored } from './storage.ts';
import { InstructionEditors } from './instructions.tsx';
import { Badge, errorText, Icon, Modal, Row, Segmented, Switch } from './ui.tsx';

const sections = [
  { id: 'behavior', category: 'General', title: 'Preferences' },
  { id: 'studio', category: 'Providers', title: 'Provider Studio' },
  { id: 'providers', category: 'Providers', title: 'Accounts' },
  { id: 'models', category: 'Providers', title: 'Models' },
  { id: 'context', category: 'Context', title: 'Summarization' },
  { id: 'instructions', category: 'Context', title: 'Instructions' },
  { id: 'memory', category: 'Context', title: 'Memory' },
  { id: 'tools', category: 'Agents & Tools', title: 'Tool Policies' },
  { id: 'agents', category: 'Agents & Tools', title: 'Agent Definitions' },
  { id: 'servers', category: 'Connections', title: 'Remote Servers' },
  { id: 'workspaces', category: 'Connections', title: 'Workspaces' },
  { id: 'daemon', category: 'Connections', title: 'Local Daemon' },
  { id: 'pairing', category: 'Connections', title: 'Pair Clients' },
  { id: 'stats', category: 'Diagnostics', title: 'Usage Statistics' },
  { id: 'storage', category: 'Diagnostics', title: 'Storage' },
  { id: 'errors', category: 'Diagnostics', title: 'Recent Errors' },
  { id: 'about', category: 'Diagnostics', title: 'Configuration' },
] as const;
type GlobalSection = typeof sections[number]['id'];
export type SettingsSection = GlobalSection | 'workspace' | 'index' | 'integrations' | 'privacy';
type MenuItem<T extends string> = { id: T; title: string; category?: string };

function SettingsLayout<T extends string>(props: {
  items: readonly MenuItem<T>[]; selected: T; select: (id: T) => void; children: JSX.Element; actions?: JSX.Element;
}) {
  const category = (item: MenuItem<T>) => item.category || item.title;
  const categories = createMemo(() => [...new Set(props.items.map(category))]);
  const active = createMemo(() => props.items.find(item => item.id === props.selected));
  const group = () => active() && category(active()!);
  const siblings = createMemo(() => props.items.filter(item => category(item) === group()));
  let body!: HTMLDivElement;
  createEffect(on(() => active()?.id, (id, previous) => {
    if (id !== previous) body.scrollTop = 0;
    const shell = body.closest('.settings-shell');
    shell?.querySelectorAll('.settings-tabs [aria-current], .settings-nav [aria-current]').forEach(item => {
      item.scrollIntoView({ block: 'nearest', inline: 'nearest' });
    });
  }));
  function navigate(event: KeyboardEvent) {
    if (event.defaultPrevented || event.isComposing || event.ctrlKey || event.metaKey) return;
    const target = event.target as HTMLElement;
    if (target.closest('.overlay') !== (event.currentTarget as HTMLElement).closest('.overlay')) return;
    const nav = target.closest('.settings-tabs, .settings-nav');
    if (!event.altKey && !nav) return;
    const horizontal = event.key === 'ArrowRight' || event.key === 'ArrowLeft';
    if (!horizontal && event.key !== 'ArrowUp' && event.key !== 'ArrowDown') return;
    const side = event.altKey ? !horizontal : nav?.classList.contains('settings-nav');
    const list = side ? siblings() : categories().map(name => props.items.find(item => category(item) === name)!);
    if (list.length < 2) return;
    const index = side ? siblings().findIndex(item => item.id === props.selected) : categories().indexOf(group()!);
    const delta = event.key === 'ArrowRight' || event.key === 'ArrowDown' ? 1 : -1;
    event.preventDefault();
    const root = event.currentTarget as HTMLElement;
    props.select(list[(index + delta + list.length) % list.length].id);
    queueMicrotask(() => root.querySelector<HTMLElement>(`${side ? '.settings-nav' : '.settings-tabs'} [aria-current]`)?.focus());
  }
  return <div class="settings-shell" onKeyDown={navigate}>
    <div class="settings-bar">
      <nav class="settings-tabs" aria-label="Settings categories" title="Alt + Left / Right: change category">
        <For each={categories()}>{(name, index) => <button aria-current={group() === name ? 'page' : undefined} onClick={() => {
          if (group() !== name) props.select(props.items.find(item => category(item) === name)!.id);
        }}><span aria-hidden="true">{index() + 1}</span>{name}</button>}</For>
      </nav>
      {props.actions}
    </div>
    <div class="settings-layout">
      <Show when={siblings().length > 1}>
        <nav class="settings-nav" aria-label="Settings sections" title="Alt + Up / Down: change section">
          <For each={siblings()}>{item => <button aria-current={props.selected === item.id ? 'page' : undefined} onClick={() => props.select(item.id)}>{item.title}</button>}</For>
        </nav>
      </Show>
      <div class="settings-body" ref={body}>{props.children}</div>
    </div>
    <footer class="settings-keys"><span>Alt ← → category</span><Show when={siblings().length > 1}><span>Alt ↑ ↓ section</span></Show><span>Esc close</span></footer>
  </div>;
}

function surfaceFor(client: CruxState, slot: 'large' | 'small') {
  const selected = client.selectedModel(slot);
  return client.state.workspace?.provider_surfaces?.find(item => item.id === selected?.provider);
}

function configModelState(client: CruxState): Models {
  const state: Models = {};
  for (const slot of ['large', 'small'] as const) {
    const model = client.state.workspace?.config.models?.[slot];
    const owner = client.state.workspace?.provider_surfaces?.find(item => item.id === model?.provider)?.owner;
    if (model && owner) state[slot] = { model, owner };
  }
  return state;
}

async function applyToAgent(client: CruxState, models: Models) {
  if (!models.large && !models.small) return;
  if (client.state.agent?.is_ready) await client.api.request(client.api.route('/agent/update'), 'POST', { state: models });
  else await client.api.request(client.api.route('/agent/init'), 'POST', { interactive: true });
}

async function setConfig(client: CruxState, scope: 0 | 1, key: string, value: unknown) {
  const workspace = client.api.workspace;
  const connection = client.api.connection;
  await client.api.request(client.api.route('/config/set'), 'POST', { scope, key, value });
  if (client.api.workspace?.id !== workspace?.id || client.api.connection !== connection) return;
  await client.refreshWorkspace();
}

type InstructionGate = { busy: () => boolean; run: (action: () => Promise<unknown>, success?: string) => Promise<boolean>; revision: () => number };

function RuntimeControlRow(props: { client: CruxState; provider: Provider; control: RuntimeControl; gate: InstructionGate }) {
  const { client } = props;
  const [resolved, setResolved] = createSignal<Record<string, any>>();
  const [value, setValue] = createSignal('');
  const [error, setError] = createSignal('');
  let generation = 0;
  const selectedModel = () => client.state.workspace?.config.models?.large?.model;
  const target = () => ({ owner: props.provider.owner, control_id: props.control.id, descriptor_digest: props.control.descriptor_digest, selection: { model_type: 'large', model_id: selectedModel() } });
  const applies = () => props.control.available && (!props.control.available_models || props.control.available_models.includes(selectedModel() ?? ''));
  createEffect(on(() => [props.gate.revision(), selectedModel(), props.control.descriptor_digest, applies()], () => {
    const current = ++generation;
    setResolved(undefined); setError('');
    if (!applies()) return;
    void client.api.request<Record<string, any>>(client.api.route('/config/runtime-control/resolve'), 'POST', { scope: 0, target: target() }).then(state => {
      if (generation !== current) return;
      setResolved(state); setValue(state.effective?.present ? String(state.effective.value) : '');
    }).catch(reason => { if (generation === current) setError(errorText(reason)); });
  }));
  function save(remove: boolean) {
    const state = resolved();
    if (!state) return;
    const hostOption = state.binding?.kind === 'host-option';
    if (!remove && !value().trim() && hostOption) remove = true;
    let converted: unknown = value();
    if (!remove) {
      if (props.control.type === 'boolean') { if (!['true', 'false'].includes(value())) { setError('Choose true or false.'); return; } converted = value() === 'true'; }
      if (props.control.type === 'integer') { if (!/^-?\d+$/.test(value().trim())) { setError('Enter a whole number.'); return; } converted = Number(value()); }
      if (props.control.type === 'number') { converted = Number(value()); if (!value().trim() || !Number.isFinite(converted)) { setError('Enter a number.'); return; } }
      if (props.control.type === 'enum' && !props.control.values?.includes(value())) { setError('Choose one of the listed values.'); return; }
    }
    setError('');
    const model = selectedModel();
    void props.gate.run(async () => {
      const next = await client.api.request<Record<string, any>>(client.api.route('/config/runtime-control'), remove ? 'DELETE' : 'PUT', { scope: 0, target: state.target, ...(remove ? {} : { value: converted }) });
      if (next.scope !== 0 || !next.scoped_known || Boolean(next.scoped?.present) === remove || (!remove && (next.runtime_dependent || JSON.stringify(next.scoped?.value) !== JSON.stringify(converted)))) throw new Error('The saved control does not match this change. Reopen Instructions to inspect the current value.');
      if (selectedModel() !== model) throw new Error('The model changed while this control was saving. Choose the control again.');
      return next.models as Models;
    }, `${props.control.label} ${remove ? 'reset' : 'updated'}.`);
  }
  const source = () => {
    const state = resolved();
    if (!applies()) return props.control.diagnostic || 'Not available for this model';
    if (!state) return error() ? '' : 'Loading…';
    if (state.runtime_dependent) return 'Decided at request time';
    if (state.global_override) return `Global override (${state.global_override.config_key})`;
    const kind = state.source?.kind === 'host-option' ? 'global setting' : state.source?.kind ?? 'absent';
    return `${kind}${state.source?.scope === 1 ? ' · workspace' : state.source?.scope === 0 ? ' · global' : ''}${state.scoped_known ? state.scoped?.present ? '' : ' · inherited' : ' · saved scope unknown'}`;
  };
  return <div class="control" classList={{ muted: !applies() }}>
    <div class="row-text"><strong>{props.control.label}<Show when={props.control.values?.length}><span class="muted"> ({props.control.values!.join('/')})</span></Show></strong><Show when={props.control.description}><small>{props.control.description}</small></Show><small class="muted">{source()}</small></div>
    <div class="control-input">
      <Show when={props.control.type === 'enum' || props.control.type === 'boolean'} fallback={<input aria-label={props.control.label} disabled={!applies()} type={['integer', 'number'].includes(props.control.type) ? 'number' : 'text'} value={value()} onInput={event => setValue(event.currentTarget.value)} onKeyDown={event => { if (event.key === 'Enter') save(false); }} />}>
        <select aria-label={props.control.label} disabled={!applies()} value={value()} onChange={event => setValue(event.currentTarget.value)}><option value="">Not set</option><For each={props.control.type === 'boolean' ? ['true', 'false'] : props.control.values}>{choice => <option value={choice}>{choice}</option>}</For></select>
      </Show>
      <button class="small" disabled={props.gate.busy() || !resolved()} onClick={() => save(false)}>Apply</button>
      <button class="ghost small" disabled={props.gate.busy() || !resolved() || !resolved()?.scoped?.present} onClick={() => save(true)} title="Remove the saved value">Reset</button>
    </div>
    <Show when={error()}><p class="form-error">{error()}</p></Show>
  </div>;
}

function ModelsSection(props: { client: CruxState; open: (section: SettingsSection) => void }) {
  const { client } = props;
  const [scope, setScope] = createSignal<'0' | '1' | 'runtime'>('0');
  const [picker, setPicker] = createSignal<'large' | 'small' | ''>('');
  const provider = () => surfaceFor(client, 'large');
  const label = (slot: 'large' | 'small') => {
    const selected = client.selectedModel(slot);
    const surface = surfaceFor(client, slot);
    return { model: surface?.models?.find(item => item.id === selected?.model)?.name ?? selected?.model ?? 'Not selected', provider: surface?.name ?? selected?.provider ?? '' };
  };
  return <div class="settings-section">
    <div class="section-head"><div><h2>Models</h2><p>{client.state.sessionID ? 'Changes also apply to the open session.' : 'Choose the models the agent uses.'}</p></div></div>
    <Row title="Model selection scope" detail="Global and workspace choices write configuration. Runtime choices do not; the selected session still retains its model."><Segmented label="Settings scope" value={scope()} onChange={setScope} options={[{ value: '0', label: 'Global' }, { value: '1', label: 'Workspace' }, { value: 'runtime', label: 'Runtime' }]} /></Row>
    <For each={[['large', 'Main model', 'Conversation, coding, and tools'], ['small', 'Small model', 'Titles, summaries, and lightweight tasks']] as const}>{([slot, title, detail]) => <div class="row">
      <div class="row-text"><strong>{title}</strong><small>{detail}</small></div>
      <div class="row-control anchor"><button class="model-button" onClick={() => setPicker(picker() === slot ? '' : slot)}><span><strong>{label(slot).model}</strong><small>{label(slot).provider}</small></span><Icon name="down" size={13} /></button>
        <Show when={picker() === slot}><ModelPopover client={client} slot={slot} scope={scope() === 'runtime' ? 'runtime' : Number(scope())} close={() => setPicker('')} /></Show>
      </div>
    </div>}</For>
    <Show when={provider()?.runtime_controls?.length}><button class="row-button" onClick={() => props.open('instructions')}><Icon name="settings" size={14} /><span>{provider()!.name} runtime controls ({provider()!.runtime_controls!.length}) are in Instructions</span><Icon name="right" size={13} /></button></Show>
  </div>;
}

type GlobalPreferences = Partial<Record<PolicyMode, string[]>> & {
  max_concurrent_subagents?: number;
  execution_mode?: string; notifications?: string; compact_mode: boolean; adaptive_theme: boolean; exclude_tools_from_search?: boolean; network_tracing?: boolean;
  disable_auto_summarize?: boolean; summarization_context_cap?: number; summarization_max_tokens?: number;
  summarization_fast_mode?: boolean; codex_compaction_v2?: boolean;
  permissions?: { disable_command_blocklist?: boolean; allow_metadata_fetch?: boolean; allowed_commands?: string[]; safe_commands?: string[]; blocked_commands?: string[] };
};

type GlobalSettings = ReturnType<typeof globalPreferences>;

function globalPreferences(client: CruxState, active: () => boolean) {
  const [menu, setMenu] = createSignal<WorkspaceMenu>();
  const preferences = () => menu()?.global;
  let loadedFor: typeof client.api.workspace;
  let read: AbortController | undefined;
  const [busy, setBusy] = createSignal(false);
  const [error, setError] = createSignal('');
  let revision = 0;
  onCleanup(() => { revision++; read?.abort(); });
  async function load(key?: string, value?: unknown) {
    read?.abort();
    const request = ++revision;
    const { workspace, connection } = client.api;
    const current = () => request === revision && workspace?.id === client.api.workspace?.id && connection === client.api.connection;
    setBusy(true); setError('');
    try {
      if (key) await setConfig(client, 0, key, value);
      if (!current()) return;
      read = new AbortController();
      const menu = await client.api.request<WorkspaceMenu>(client.api.route('/config/menu'), 'GET', undefined, read.signal);
      if (menu.version !== 1) throw new Error(`Unsupported settings version ${menu.version}`);
      if (current()) { loadedFor = client.api.workspace; setMenu(menu); }
    } catch (reason) { if (current()) setError(errorText(reason)); }
    finally { if (current()) setBusy(false); }
  }
  createEffect(on([() => client.state.workspace?.id, () => client.state.workspace?.connection_name, () => client.state.connected], () => {
    revision++; read?.abort(); loadedFor = undefined; setMenu(undefined); setBusy(false); setError('');
    if (active() && client.state.connected) void load();
  }));
  createEffect(on(active, visible => {
    if (visible && client.state.connected && !busy() && loadedFor !== client.api.workspace) void load();
  }, { defer: true }));
  return { menu, preferences, error, busy, setBusy, load };
}

function BehaviorSection(props: { client: CruxState; updates?: Updates; global: GlobalSettings; tools: (mode: PolicyMode) => void }) {
  const { client } = props;
  const { preferences, error, busy, setBusy, load } = props.global;
  const commands = [
    ['allowed_commands', 'Unblocked Commands', 'Remove these commands from the built-in blocklist.'],
    ['safe_commands', 'Extra Safe Commands', 'Command prefixes that skip approval prompts.'],
    ['blocked_commands', 'Extra Blocked Commands', 'Block these commands even when the built-in blocklist is off.'],
  ] as const;
  const savedTransparency = readStored<number>('backdrop-transparency');
  const [transparency, setTransparency] = createSignal(typeof savedTransparency === 'number' && Number.isFinite(savedTransparency) ? Math.max(0, Math.min(100, savedTransparency)) : 75);
  return <div class="settings-section">
    <div class="section-head"><div><h2>Preferences</h2><p>Native interaction settings and browser alerts.</p></div></div>
    <Show when={client.state.startup?.native_updates && props.updates}>{updates => <UpdatePreferences updates={updates()} />}</Show>
    <div class="subhead"><h3>Messages sent while Crux is working</h3></div>
    <div class="choice-cards"><For each={[['queue', 'Queue', 'Let the current turn finish, then run the next message.'], ['steer', 'Steer', 'Interrupt generation and tools to redirect the current turn. Summarization finishes first.']] as const}>{([mode, title, detail]) => <button class="choice-card" aria-pressed={client.state.deliveryMode === mode} disabled={client.state.deliverySaving} onClick={() => client.attempt(() => client.setDeliveryMode(mode))}><Icon name={mode} size={20} /><strong>{title}</strong><small>{detail}</small></button>}</For></div>
    <Show when={error()}><p class="form-error" role="alert">{error()} <button disabled={busy()} onClick={() => void load()}>Reload</button></p></Show>
    <Show when={preferences()} fallback={<p class="muted">{busy() ? 'Loading global preferences…' : 'Global preferences unavailable.'}</p>}>{prefs => <>
      <Row title="Default Execution Mode" detail="Backend used on launch. Remote uses a saved mTLS connection.">
        <select aria-label="Default Execution Mode" disabled={busy()} value={prefs().execution_mode || 'in-process'} onChange={e => void load('options.execution_mode', e.currentTarget.value)}><option value="in-process">In-process</option><option value="local-daemon">Local daemon</option><option value="remote">Remote</option></select>
      </Row>
      <NumberSetting client={client} title="Concurrent subagents" detail="Shared across local Crux sessions. 0 means unlimited. Lowering the limit does not stop running agents." keyPath="options.max_concurrent_subagents" value={prefs().max_concurrent_subagents ?? 0} refresh={load} />
      <Row title="Include tools in search" detail="Search tool calls and results, including collapsed output."><Switch label="Include tools in search" disabled={busy()} checked={!prefs().exclude_tools_from_search} onChange={v => void load('options.tui.exclude_tools_from_search', !v)} /></Row>
      <Row title="Compact TUI Mode" detail="Hide the terminal sidebar and reduce spacing."><Switch label="Compact TUI Mode" disabled={busy()} checked={prefs().compact_mode} onChange={v => void load('options.tui.compact_mode', v)} /></Row>
      <Row title="Adaptive Terminal Theme" detail="Follow the terminal’s light and dark color scheme."><Switch label="Adaptive Terminal Theme" disabled={busy()} checked={prefs().adaptive_theme} onChange={v => void load('options.tui.adaptive_theme', v)} /></Row>
      <Row title="Network Traffic Tracing" detail="Record HTTP and WebSocket traffic in the workspace database. Reopen the workspace to apply."><Switch label="Network Traffic Tracing" disabled={busy()} checked={!!prefs().network_tracing} onChange={v => void load('options.network_tracing', v)} /></Row>
      <Row title="Bash Command Blocklist" detail="Use the built-in command and package manager blocklist."><Switch label="Bash Command Blocklist" disabled={busy()} checked={!prefs().permissions?.disable_command_blocklist} onChange={v => void load('permissions.disable_command_blocklist', !v)} /></Row>
      <Row title="Allow Cloud Metadata Fetch" detail="Allow fetch and download tools to reach cloud instance metadata addresses."><Switch label="Allow Cloud Metadata Fetch" disabled={busy()} checked={!!prefs().permissions?.allow_metadata_fetch} onChange={v => void load('permissions.allow_metadata_fetch', v)} /></Row>
      <For each={commands}>{([key, title, detail]) => <Row title={title} detail={detail}>
        <form class="inline-form" onSubmit={e => {
          e.preventDefault();
          void load(`permissions.${key}`, String(new FormData(e.currentTarget).get('commands')).split(/[,\n]/).map(s => s.trim()).filter(Boolean));
        }}><textarea name="commands" aria-label={title} rows={2} placeholder="One per line" value={prefs().permissions?.[key]?.join('\n') ?? ''} /><button disabled={busy()}>Save</button></form>
      </Row>}</For>
      <Row title="Global Allowed Tools" detail="An empty list allows all non-blocked tools."><button onClick={() => props.tools('enabled_tools')}>Edit whitelist ({prefs().enabled_tools?.length ?? 0})</button></Row>
      <Row title="Global Blocked Tools" detail="Takes priority over the whitelist."><button onClick={() => props.tools('blocked_tools')}>Edit blacklist ({prefs().blocked_tools?.length ?? 0})</button></Row>
      <Row title="Notifications" detail="Terminal notifications are separate from browser alerts."><select aria-label="Terminal notifications" disabled={busy()} value={prefs().notifications || 'auto'} onChange={e => void load('options.notifications', e.currentTarget.value)}><option value="auto">Auto</option><option value="native">Native</option><option value="osc">OSC</option><option value="bell">Bell</option><option value="disabled">Disabled</option></select></Row>
      <Row title="Reset User Config" detail="Back up crux.json and cruxrc and restore defaults. Conversations, projects and server keys are preserved.">
        <button disabled={busy()} onClick={() => {
          if (!confirm('Back up and reset this client’s global configuration? Restart Crux afterwards to load the defaults.')) return;
          setBusy(true);
          void client.attempt(async () => {
            const result = await client.api.request<{ backup: string }>('/ui/settings/reset', 'POST', {});
            client.toast(result.backup ? `Backup: ${result.backup}. Restart Crux to load defaults.` : 'No user configuration files existed.', 'success');
          }).finally(() => setBusy(false));
        }}>Reset user config</button>
      </Row>
    </>}</Show>
    <div class="subhead"><h3>Permissions</h3></div>
    <p class="muted">Choose Normal, Plan, YOLO, or Plan + YOLO from the mode dropdown beside the composer. Plan belongs to the session; YOLO auto-approves tool requests across this running workspace until changed or the host restarts.</p>
    <Show when={document.documentElement.classList.contains('desktop')}>
      <div class="subhead"><h3>Appearance</h3></div>
      <Row title="Background transparency" detail="Adjust the translucent desktop backdrop without fading text or controls.">
        <input type="range" min="0" max="100" step="1" aria-label="Background transparency" value={transparency()} onInput={event => { const value = Number(event.currentTarget.value); setTransparency(value); document.documentElement.style.setProperty('--backdrop-opacity', String(1 - value / 100)); writeStored('backdrop-transparency', value); }} />
        <output>{transparency()}%</output>
      </Row>
    </Show>
    <div class="subhead"><h3>Browser notifications</h3></div>
    <Row title="Notify when away" detail="Desktop alerts for completed turns, background tasks, permission requests, and questions when this tab is not focused. Applies to this tab until reload; terminal notification settings are unchanged.">
      <button disabled={client.state.notificationsBusy} onClick={() => void client.setNotifications(!client.state.notificationsEnabled)}>{client.state.notificationsBusy ? 'Requesting permission…' : client.state.notificationsEnabled ? 'Disable notifications' : 'Enable notifications'}</button>
    </Row>
    <p class="muted small-text" role="status">{client.state.notificationsEnabled ? 'Notifications enabled for this tab.' : 'Notifications disabled for this tab.'} Permission: {client.state.notificationPermission}.</p>
    <Show when={client.state.notificationError}><p class="form-error" role="alert">{client.state.notificationError}</p></Show>
    <button disabled={!client.state.notificationsEnabled || client.state.notificationsBusy} onClick={client.testNotification}>Send test notification</button>
  </div>;
}

function NumberSetting(props: { client: CruxState; title: string; detail: string; keyPath: string; value: number; refresh?: () => Promise<void> }) {
  const [value, setValue] = createSignal(String(props.value ?? 0));
  const [error, setError] = createSignal('');
  createEffect(on(() => props.value, next => setValue(String(next ?? 0)), { defer: true }));
  return <Row title={props.title} detail={<>{props.detail}<Show when={error()}><span class="bad"> {error()}</span></Show></>}>
    <form class="inline-form" onSubmit={event => {
      event.preventDefault();
      if (!/^\d+$/.test(value().trim())) { setError('Enter a non-negative whole number.'); return; }
      setError('');
      void props.client.attempt(async () => {
        await setConfig(props.client, 0, props.keyPath, Number(value()));
        await props.refresh?.();
        props.client.toast('Saved globally.', 'success');
      });
    }}><input class="narrow" type="number" min="0" aria-label={props.title} value={value()} onInput={event => setValue(event.currentTarget.value)} /><button class="small" disabled={value() === String(props.value ?? 0)}>Save</button></form>
  </Row>;
}

type WorkspaceOption = { key: string; label: string; description: string; type: string; editable: boolean; overridden: boolean; value: unknown; inherited_value: unknown };
type PolicyMode = 'blocked_tools' | 'enabled_tools' | 'default_active_tools';
type ToolCatalog = {
  groups: { Name: string; Summary: string; Members: string[] }[];
  builtins: { Name: string; PrimaryGroup: string; Summary: string; DefaultActive: boolean }[];
  default_baseline: string[];
  mcp_servers: string[];
};
type WorkspaceMenu = { version: number; tools: ToolCatalog; global: GlobalPreferences; sections: (MenuItem<string> & { editor?: string; options: WorkspaceOption[] })[] };
const settingDisplay = (value: unknown) => Array.isArray(value) ? value.join(', ') : String(value ?? '');

function WorkspaceSection(props: { client: CruxState; initial: SettingsSection; close: () => void }) {
  const [selected, setSelected] = createSignal<string>(props.initial === 'workspace' ? '' : props.initial);
  const { client } = props;
  const [menu, setMenu] = createSignal<WorkspaceMenu>();
  const [error, setError] = createSignal('');
  const [busy, setBusy] = createSignal(false);
  let generation = 0;
  let read: AbortController | undefined;
  onCleanup(() => { generation++; read?.abort(); });
  async function load(option?: WorkspaceOption, value?: unknown) {
    read?.abort();
    const token = ++generation;
    const { workspace, connection } = client.api;
    const current = () => token === generation && workspace?.id === client.api.workspace?.id && connection === client.api.connection;
    setBusy(true);
    setError('');
    try {
      if (option) {
        await client.api.request(client.api.route(value === undefined ? '/config/remove' : '/config/set'), 'POST', { scope: 1, key: option.key, value });
        if (!current()) return;
        await client.refreshWorkspace();
        if (!current()) return;
      }
      read = new AbortController();
      const doc = await client.api.request<WorkspaceMenu>(client.api.route('/config/menu'), 'GET', undefined, read.signal);
      if (doc.version !== 1) throw new Error(`Unsupported workspace settings version ${doc.version}`);
      if (current()) {
        setMenu(doc);
        if (!selected()) setSelected(doc.sections[0]?.id ?? '');
      }
    } catch (err) { if (current()) setError(errorText(err)); }
    finally { if (current()) setBusy(false); }
  }
  createEffect(on([() => client.state.workspace?.id, () => client.state.workspace?.connection_name, () => client.state.connected], () => {
    generation++; read?.abort(); setBusy(false); setMenu(undefined);
    if (client.state.connected) void load();
  }));
  const currentSection = () => menu()?.sections.find(item => item.id === selected());
  return <SettingsLayout items={menu()?.sections ?? []} selected={selected()} select={setSelected}
    actions={<button class="ghost small" disabled={busy() || !client.state.connected} onClick={() => void load()}>Refresh menu</button>}>
    <Show when={error()}><p class="form-error" role="alert">{error()}</p></Show>
    <Show when={currentSection()} fallback={<p class="muted">{!client.state.connected ? 'Connect to a workspace to view settings.' : busy() ? 'Loading workspace settings…' : 'This section is unavailable in this workspace.'}</p>}>{section => <>
      <Show when={section().editor === 'session-privacy'}>
        <Show when={client.state.sessionID && section().options.some(o => o.editable)} fallback={<p class="muted">{client.state.sessionID ? 'Path privacy is read-only in this workspace.' : 'Open a session to configure path privacy.'}</p>}>
          <PathTranslation client={client} close={props.close} />
        </Show>
      </Show>
      <Show when={section().editor === 'codebase-index'}><IndexSettings client={client} fields={section().options} /></Show>
      <Show when={section().editor === 'mcp' && section().options.some(o => o.editable)}><IntegrationsSettings client={client} /></Show>
      <Show when={section().editor === 'tool-policy'}><ToolsSection client={client} workspace={{ get catalog() { return menu()!.tools; }, get options() { return section().options; }, get busy() { return busy(); }, load }} /></Show>
      <Show when={!section().editor || !['session-privacy', 'codebase-index', 'mcp', 'tool-policy'].includes(section().editor!) || (section().editor === 'mcp' && !section().options.some(o => o.editable))}>
        <div class="section-head"><h2>{section().title}</h2></div>
        <For each={section().options}>{option =>
        <Row title={option.label} detail={`${option.description} ${option.overridden ? `Workspace override · inherited: ${settingDisplay(option.inherited_value)}` : 'Inherited'}`}>
          <Show when={!section().editor && option.editable && ['boolean', 'list'].includes(option.type)} fallback={<code>{JSON.stringify(option.value)}</code>}>
            <Show when={option.type === 'boolean'} fallback={<form class="inline-form" onSubmit={event => {
              event.preventDefault();
              const list = String(new FormData(event.currentTarget).get('list')).split('\n').map(item => item.trim()).filter(Boolean);
              void load(option, list);
            }}><textarea name="list" aria-label={option.label} placeholder="One entry per line" value={Array.isArray(option.value) ? option.value.join('\n') : ''} /><button disabled={busy()}>Save</button></form>}>
              <Switch label={option.label} disabled={busy()} checked={option.value === true} onChange={value => void load(option, value)} />
            </Show>
            <Show when={option.overridden}><button disabled={busy()} onClick={() => void load(option)}>Reset</button></Show>
          </Show>
        </Row>
      }</For></Show>
    </>}</Show>
  </SettingsLayout>;
}

function ContextSection(props: { client: CruxState; global: GlobalSettings }) {
  const { client } = props;
  const { preferences, error, busy, load } = props.global;
  const toggle = (key: string, value: boolean) => void load(`options.${key}`, value);
  return <div class="settings-section">
    <div class="section-head"><div><h2>Context & summarization</h2><p>Global client preferences for provider calls across workspaces.</p></div></div>
    <Show when={error()}><p class="form-error" role="alert">{error()} <button disabled={busy()} onClick={() => void load()}>Reload</button></p></Show>
    <Show when={preferences()}>{options => <fieldset class="settings-controls" disabled={busy()}>
    <Row title="Automatic summarization" detail="Summarize the session when the context window fills up."><Switch label="Automatic summarization" checked={!options().disable_auto_summarize} onChange={value => toggle('disable_auto_summarize', !value)} /></Row>
    <NumberSetting client={client} title="Context window cap" detail="Summarize earlier than the model limit. 0 uses the model default." refresh={load} keyPath="options.summarization_context_cap" value={options().summarization_context_cap ?? 0} />
    <NumberSetting client={client} title="Summary output tokens" detail="Maximum length of a summary. 0 uses the model default." refresh={load} keyPath="options.summarization_max_tokens" value={options().summarization_max_tokens ?? 0} />
    <Row title="Codex fast mode for summaries" detail="Use Codex fast mode when summarizing."><Switch label="Codex fast mode" checked={Boolean(options().summarization_fast_mode)} onChange={value => toggle('summarization_fast_mode', value)} /></Row>
    <Row title="Codex compaction v2" detail="Experimental compaction for Codex models."><Switch label="Codex compaction v2" checked={Boolean(options().codex_compaction_v2)} onChange={value => toggle('codex_compaction_v2', value)} /></Row>
    </fieldset>}</Show>
  </div>;
}

const instructionSections = ['identity', 'critical_rules', 'code_references', 'workflow', 'operating_constraints', 'decision_making', 'editing_files', 'whitespace', 'task_completion', 'memory', 'code_conventions', 'tool_usage', 'proactiveness', 'final_answers'];

function InstructionsSection(props: { client: CruxState }) {
  const { client } = props;
  const [preview, setPreview] = createSignal<{ provider_id: string; model_id: string; policy: string; sections: { kind: string; stability: string; text: string; cache_boundary?: boolean }[] }>();
  const [busy, setBusy] = createSignal(false);
  const options = () => client.state.workspace?.config.options ?? {};
  const mode = () => options().instruction_mode ?? 'all';
  const disabled = () => (options().disabled_instruction_sections ?? []) as string[];
  const provider = () => client.state.workspace?.provider_surfaces?.find(item => item.id === client.state.workspace?.config.models?.large?.provider);
  const nativeText = () => { const instructions = provider()?.instructions; return Boolean(instructions?.profiles[instructions.default]?.trim()); };
  const profile = () => client.state.workspace?.config.providers?.[provider()?.id ?? '']?.tooling_instructions || provider()?.instructions?.selection_default || 'crux';
  const [revision, setRevision] = createSignal(0);
  let previewGeneration = 0;
  let attachmentGeneration = 0;
  let disposed = false;
  onCleanup(() => { disposed = true; attachmentGeneration++; previewGeneration++; });
  createEffect(on(() => [client.state.workspace?.connection_name, client.state.workspace?.id], () => {
    attachmentGeneration++;
    previewGeneration++;
    setPreview(undefined);
    setBusy(false);
    setRevision(value => value + 1);
  }));
  async function loadPreview() {
    const current = ++previewGeneration;
    const connection = client.api.connection;
    const result = await client.api.request<NonNullable<ReturnType<typeof preview>>>(client.api.route('/agent/instructions'));
    if (!disposed && connection === client.api.connection && current === previewGeneration) setPreview(result);
  }
  async function change(action: () => Promise<unknown>, success = 'Instructions updated.') {
    if (busy() || disposed || !client.state.workspace) return false;
    const workspaceID = client.state.workspace.id;
    const connection = client.api.connection;
    const generation = attachmentGeneration;
    const current = () => !disposed && generation === attachmentGeneration && connection === client.api.connection && client.state.workspace?.id === workspaceID;
    const requireWorkspace = () => {
      if (!current()) throw new Error('Instructions were saved for the original workspace. Reopen it to apply the updated agent settings.');
    };
    setBusy(true);
    try {
      const models = await action();
      requireWorkspace();
      await client.refreshWorkspace();
      requireWorkspace();
      await applyToAgent(client, models && typeof models === 'object' && ('large' in models || 'small' in models) ? models as Models : configModelState(client));
      requireWorkspace();
      previewGeneration++;
      setPreview(undefined);
      client.toast(success, 'success');
      return true;
    } catch (reason) {
      if (current()) client.toast(errorText(reason), 'error');
      return false;
    } finally {
      if (current()) {
        setRevision(value => value + 1);
        setBusy(false);
      }
    }
  }
  const gate: InstructionGate = { busy, run: change, revision };
  return <div class="settings-section">
    <div class="section-head"><div><h2>Instructions</h2><p>Edit native files, session overrides, and shared tooling settings.</p></div><button disabled={busy()} onClick={() => client.attempt(loadPreview)}><Icon name="eye" size={14} />Preview</button></div>
    <InstructionEditors client={client} saved={() => { previewGeneration++; setPreview(undefined); }} />
    <div class="subhead"><h3>Shared instruction sources</h3><Badge>Saved globally</Badge></div>
    <div class="choice-cards three"><For each={[['all', 'Tooling + project', 'Crux tooling guidance and project context files.'], ['project', 'Project only', 'Project context without tooling guidance.'], ['native', 'Tooling only', 'Tooling guidance without project context.']] as const}>{([value, title, detail]) => <button class="choice-card" aria-pressed={mode() === value} disabled={busy()} onClick={() => change(() => client.api.request(client.api.route('/config/set'), 'POST', { scope: 0, key: 'options.instruction_mode', value }))}><strong>{title}</strong><small>{detail}</small></button>}</For></div>
    <Show when={nativeText() && provider()?.owner}><Row title={`Use ${provider()!.name}'s native tooling instructions`} detail="Replaces the Crux sections below with the provider's own guidance."><Switch label="Native tooling instructions" checked={profile() === 'native'} disabled={busy()} onChange={value => change(() => client.api.request(client.api.route('/config/provider-tooling'), 'PUT', { scope: 0, owner: provider()!.owner, profile: value ? 'native' : 'crux' }))} /></Row></Show>
    <Show when={provider()?.owner}><Row title="Tooling inheritance" detail="Remove the global tooling override. Workspace settings and the provider default still apply."><button disabled={busy()} onClick={() => change(() => client.api.request(client.api.route('/config/provider-tooling'), 'DELETE', { scope: 0, owner: provider()!.owner }), 'Global tooling override removed.')}>Reset global tooling override</button></Row></Show>
    <Show when={provider()}>{selected => <Show when={selected().runtime_controls?.length}><div class="subhead"><h3>{selected().name} runtime controls</h3></div><For each={selected().runtime_controls}>{control => <RuntimeControlRow client={client} provider={selected()} control={control} gate={gate} />}</For></Show>}</Show>
    <div class="subhead"><h3>Crux sections</h3><Show when={profile() === 'native'}><Badge>replaced by native</Badge></Show></div>
    <div class="check-grid"><For each={instructionSections}>{section => <label class="check" classList={{ muted: profile() === 'native' }}><input type="checkbox" disabled={busy() || profile() === 'native'} checked={!disabled().includes(section)} onChange={event => { const enabled = event.currentTarget.checked; const next = enabled ? disabled().filter(item => item !== section) : [...disabled(), section]; void change(() => client.api.request(client.api.route('/config/set'), 'POST', { scope: 0, key: 'options.disabled_instruction_sections', value: next })); }} />{section.replaceAll('_', ' ')}</label>}</For></div>
    <Show when={preview()}>{value => <Modal title="Native workspace instructions" subtitle={`${value().provider_id} / ${value().model_id}`} close={() => { previewGeneration++; setPreview(undefined); }} size="large"><div class="modal-body stack"><For each={value().sections}>{section => <section class="card"><header class="card-head"><Badge>{section.kind}</Badge><Badge>{value().policy === 'anthropic' ? (section.stability === 'static' ? 'Cached' : 'Uncached') : section.stability}</Badge><Show when={section.cache_boundary}><Badge>Cache boundary</Badge></Show></header><Markdown text={section.text} class="compact" /></section>}</For></div></Modal>}</Show>
  </div>;
}

function AgentsSection(props: { client: CruxState }) {
  const { client } = props;
  const models = createMemo(() => (client.state.workspace?.provider_surfaces ?? []).filter(provider => provider.available && !client.state.workspace?.config.providers?.[provider.id]?.disable).flatMap(provider => (provider.models ?? []).map(model => `${provider.id}/${model.id}`)).sort());
  const [form, setForm] = createSignal({ scope: 'project', name: '', description: '', instructions: '', model: '', tools: '', script: false, path: '', timeout: '', variables: '' });
  const [busy, setBusy] = createSignal(false);
  const [error, setError] = createSignal('');
  const update = (patch: Partial<ReturnType<typeof form>>) => setForm(value => ({ ...value, ...patch }));
  let disposed = false;
  let attachmentGeneration = 0;
  onCleanup(() => { disposed = true; attachmentGeneration++; });
  createEffect(on(() => [client.state.workspace?.connection_name, client.state.workspace?.id], () => {
    attachmentGeneration++;
    setBusy(false);
    setError('');
  }));
  const [fileRevision, setFileRevision] = createSignal(0);
  async function create(event: SubmitEvent) {
    event.preventDefault();
    if (busy() || disposed) return;
    const workspaceID = client.api.workspace?.id;
    if (!workspaceID) return;
    const connection = client.api.connection;
    const generation = attachmentGeneration;
    const current = () => !disposed && generation === attachmentGeneration && connection === client.api.connection && workspaceID === client.api.workspace?.id && workspaceID === client.state.workspace?.id;
    const route = client.api.route('/agent/definitions');
    setError('');
    const value = form();
    try {
      if (!value.name.trim()) throw new Error('A name is required.');
      if (!value.description.trim()) throw new Error('A description is required.');
      if (!value.instructions.trim()) throw new Error('Instructions are required.');
      const model = value.model || models()[0];
      if (!model) throw new Error('No configured models are available.');
      const raw = value.tools.trim();
      let tools: string[] = [];
      if (raw && raw !== 'none') {
        tools = raw.split(',').map(item => item.trim());
        if (tools.some(item => !item)) throw new Error('Tools cannot contain an empty name.');
        if (new Set(tools).size !== tools.length) throw new Error('A tool is listed more than once.');
        if (tools.includes('*') && tools.length !== 1) throw new Error('The wildcard tool must be the only tool.');
      }
      let script: Record<string, unknown> | undefined;
      if (value.script) {
        if (!value.path.trim()) throw new Error('A script path is required.');
        let variables = {};
        if (value.variables.trim()) { try { variables = JSON.parse(value.variables); } catch (reason) { throw new Error(`Invalid script variables JSON: ${errorText(reason)}`); } }
        script = { path: value.path.trim(), timeout: value.timeout.trim() || undefined, variables };
        if (!tools.includes('*') && !tools.includes('script')) tools.push('script');
      } else if (tools.includes('script')) throw new Error('Enable the script to use the script tool.');
      setBusy(true);
      const result = await client.api.request<{ path: string }>(route, 'POST', { scope: value.scope, name: value.name.trim(), description: value.description.trim(), instructions: value.instructions, model, tools, ...(script ? { script } : {}) });
      if (!current()) return;
      setFileRevision(n => n + 1);
      client.toast(`Agent definition created at ${result.path}`, 'success');
      if (form() === value) setForm({ ...value, name: '', description: '', instructions: '', tools: '', script: false, path: '', timeout: '', variables: '' });
    } catch (reason) { if (current()) setError(errorText(reason)); }
    finally { if (current()) setBusy(false); }
  }
  return <div class="settings-section">
    <div class="section-head"><div><h2>Agent definitions</h2><p>Project definitions override user definitions with the same name.</p></div></div>
    <AgentFiles client={client} revision={fileRevision()} />
    <div class="subhead"><h3>New definition</h3></div>
    <form class="stack" onSubmit={create}>
      <Row title="Location" detail="Project definitions live in this repository; user definitions apply everywhere."><Segmented label="Definition scope" value={form().scope} onChange={scope => update({ scope })} options={[{ value: 'project', label: 'Project' }, { value: 'user', label: 'User' }]} /></Row>
      <label class="field"><span>Name</span><input aria-label="Agent name" placeholder="reviewer" value={form().name} onInput={event => update({ name: event.currentTarget.value })} /></label>
      <label class="field"><span>Description</span><input aria-label="Agent description" placeholder="Reviews changes for correctness" value={form().description} onInput={event => update({ description: event.currentTarget.value })} /></label>
      <label class="field"><span>Instructions</span><textarea required aria-label="Agent instructions" rows={8} placeholder="Describe the agent’s task, scope, and expected output." value={form().instructions} onInput={event => update({ instructions: event.currentTarget.value })} /></label>
      <label class="field"><span>Model</span><select aria-label="Agent model" value={form().model || models()[0] || ''} onChange={event => update({ model: event.currentTarget.value })}><For each={models()} fallback={<option value="">No configured models</option>}>{model => <option value={model}>{model}</option>}</For></select></label>
      <label class="field"><span>Tools</span><input aria-label="Agent tools" placeholder="none, *, or comma-separated tool names" value={form().tools} onInput={event => update({ tools: event.currentTarget.value })} /></label>
      <Row title="Run a script" detail="Give the agent a bounded script tool."><Switch label="Run a script" checked={form().script} onChange={script => update({ script })} /></Row>
      <Show when={form().script}>
        <label class="field"><span>Script path</span><input aria-label="Script path" placeholder="./scripts/task.py" value={form().path} onInput={event => update({ path: event.currentTarget.value })} /></label>
        <label class="field"><span>Timeout</span><input aria-label="Script timeout" placeholder="2m" value={form().timeout} onInput={event => update({ timeout: event.currentTarget.value })} /></label>
        <label class="field"><span>Variables (JSON)</span><textarea aria-label="Script variables" rows={3} placeholder={'{"input":{"required":true}}'} value={form().variables} onInput={event => update({ variables: event.currentTarget.value })} /></label>
      </Show>
      <Show when={error()}><p class="form-error" role="alert">{error()}</p></Show>
      <div class="actions"><span class="spacer" /><button class="primary" disabled={busy()}>Create definition</button></div>
    </form>
  </div>;
}

function AdvancedConfiguration(props: { client: CruxState }) {
  const { client } = props;
  const workspaceID = client.state.workspace!.id;
  const root = client.api.route('');
  const connection = client.api.connection;
  const [scope, setScope] = createSignal('1');
  const [key, setKey] = createSignal('');
  const [value, setValue] = createSignal('');
  const [busy, setBusy] = createSignal(false);
  const [error, setError] = createSignal('');
  const [status, setStatus] = createSignal('');
  let disposed = false;
  onCleanup(() => { disposed = true; });
  const current = () => !disposed && client.api.connection === connection && client.state.workspace?.id === workspaceID && client.api.workspace?.id === workspaceID;
  async function save(remove: boolean) {
    if (busy() || !current()) return;
    setError(''); setStatus('');
    const path = key().trim();
    const selectedScope = scope();
    if (!path) { setError('Enter a configuration key.'); return; }
    if (selectedScope !== '0' && selectedScope !== '1') { setError('Choose Global or Workspace scope.'); return; }
    let parsed: unknown;
    if (!remove) {
      try { parsed = JSON.parse(value()); }
      catch { setError('Enter a JSON value, such as true, 1024, "text", an array, or an object.'); return; }
    }
    const providerID = !remove && path.startsWith('providers.') && path.endsWith('.disable') ? path.slice('providers.'.length, -'.disable'.length) : '';
    const owner = providerID ? client.state.workspace?.provider_surfaces?.find(provider => provider.id === providerID)?.owner : undefined;
    if (providerID && !owner) { setError('The provider has no active native owner. Open Providers to inspect its availability.'); return; }
    setBusy(true);
    let saved = false;
    try {
      await client.api.request(`${root}/config/${remove ? 'remove' : 'set'}`, 'POST', { scope: Number(selectedScope), key: path, ...(!remove ? { value: parsed, ...(owner ? { owner } : {}) } : {}) });
      saved = true;
      if (!current()) return;
      await client.refreshWorkspace();
      if (!current()) return;
      setStatus(`${remove ? 'Removed' : 'Saved'} ${path} ${remove ? 'from' : 'in'} ${selectedScope === '0' ? 'global' : 'workspace'} configuration.`);
    } catch (reason) {
      if (current()) setError(`${saved ? 'Configuration was saved, but refreshing the current view failed: ' : ''}${errorText(reason)}`);
    } finally { if (current()) setBusy(false); }
  }
  return <details class="card">
    <summary>Advanced configuration</summary>
    <form class="stack" aria-label="Advanced configuration" onSubmit={event => { event.preventDefault(); void save(false); }}>
      <p class="muted small-text">Set a native configuration key or remove its saved override. Hooks, LSP definitions, tool lists, and other native settings use the same configuration as the CLI. Use Models and Providers for model selection and sign-in.</p>
      <fieldset class="stack" disabled={busy()}>
        <label class="field"><span>Scope</span><select aria-label="Configuration write scope" value={scope()} onChange={event => { setScope(event.currentTarget.value); setStatus(''); }}><option value="1">Workspace</option><option value="0">Global</option></select></label>
        <label class="field"><span>Configuration key</span><input required aria-label="Configuration key" placeholder="options.disabled_tools" value={key()} onInput={event => { setKey(event.currentTarget.value); setStatus(''); }} /></label>
        <label class="field"><span>JSON value</span><textarea aria-label="Configuration JSON value" rows={5} spellcheck={false} autocomplete="off" placeholder={'["bash"]'} value={value()} onInput={event => { setValue(event.currentTarget.value); setStatus(''); }} /></label>
        <div class="actions"><button type="button" disabled={!key().trim()} onClick={() => void save(true)}>Remove saved override</button><span class="spacer" /><button class="primary" disabled={!key().trim() || !value().trim()}>Save configuration</button></div>
      </fieldset>
      <Show when={busy()}><p class="muted" role="status">Updating native configuration…</p></Show>
      <Show when={error()}><p class="form-error" role="alert">{error()}</p></Show>
      <Show when={status()}><p role="status">{status()}</p></Show>
      <p class="muted small-text">Removing an override exposes any inherited value. Native settings determine when a change takes effect; LSP settings may require restarting language servers in Integrations. Values below are redacted and are not loaded into this editor.</p>
    </form>
  </details>;
}

function AboutSection(props: { client: CruxState }) {
  const { client } = props;
  const [provenance, setProvenance] = createSignal<Record<string, any>>();
  const [showProvenance, setShowProvenance] = createSignal(false);
  const [showConfig, setShowConfig] = createSignal(false);
  const [needsInit, setNeedsInit] = createSignal<boolean>();
  const [errors, setErrors] = createSignal<string[]>([]);
  const [loading, setLoading] = createSignal(false);
  let controller: AbortController | undefined;
  async function load() {
    controller?.abort();
    setLoading(false); setErrors([]); setProvenance(undefined); setNeedsInit(undefined);
    if (!client.state.connected || !client.api.workspace) return;
    const request = new AbortController(); controller = request;
    const root = client.api.route('');
    setLoading(true);
    const failures: string[] = [];
    await Promise.all([
      client.api.request<Record<string, any>>(`${root}/config-view`, 'GET', undefined, request.signal).then(value => { if (!request.signal.aborted) setProvenance(value); }).catch(reason => failures.push(`Model provenance: ${errorText(reason)}`)),
      client.api.request<{ needs_init: boolean }>(`${root}/project/needs-init`, 'GET', undefined, request.signal).then(value => { if (!request.signal.aborted) setNeedsInit(value.needs_init); }).catch(reason => failures.push(`Project initialization: ${errorText(reason)}`)),
    ]);
    if (!request.signal.aborted) { setErrors(failures); setLoading(false); }
  }
  createEffect(on(() => [client.state.workspace?.connection_name, client.state.workspace?.id, client.state.connected, client.state.workspace?.authority?.revision, client.state.workspace?.authority?.digest], () => void load()));
  onCleanup(() => controller?.abort());
  return <div class="settings-section">
    <div class="section-head"><div><h2>Configuration</h2><p>Native system, user, workspace, and runtime precedence applies.</p></div><button disabled={loading() || !client.state.connected} onClick={() => void load()}>Refresh configuration</button></div>
    <Show when={loading()}><p role="status">Loading configuration details…</p></Show>
    <For each={errors()}>{error => <p class="form-error" role="alert">{error}</p>}</For>
    <dl class="meta wide">
      <dt>Version</dt><dd>{client.state.startup?.version}</dd>
      <dt>Global settings</dt><dd><code>{client.state.startup?.settings_path}</code></dd>
      <dt>Workspace</dt><dd><code>{client.state.workspace?.path}</code></dd>
      <dt>Workspace data</dt><dd><code>{client.state.workspace?.data_dir}</code></dd>
    </dl>
    <Row title="Project instructions" detail={needsInit() === undefined ? 'Initialization status is unavailable.' : needsInit() ? 'This project has not been initialized.' : 'Generate or refresh the project instructions file with the agent.'}><button disabled={!client.state.agent?.is_ready} onClick={() => client.attempt(async () => { await client.initializeProject(); client.toast('Project initialization started.', 'success'); })}>Initialize</button></Row>
    <details class="card" onToggle={e => setShowProvenance(e.currentTarget.open)}><summary>Model provenance</summary><Show when={showProvenance() && provenance()} fallback={<p class="muted small-text">{loading() ? 'Loading…' : 'Model provenance is unavailable.'}</p>}><pre>{JSON.stringify(provenance(), null, 2)}</pre></Show></details>
    <Show when={client.state.workspace && JSON.stringify([client.state.workspace.connection_name ?? '', client.state.workspace.id])} keyed>{_attachment => <AdvancedConfiguration client={client} />}</Show>
    <details class="card" onToggle={e => setShowConfig(e.currentTarget.open)}><summary>Effective configuration (redacted)</summary><Show when={showConfig()}><pre>{JSON.stringify(client.state.workspace?.config, null, 2)}</pre></Show></details>
  </div>;
}

function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return '0 B';
  const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB'];
  const i = Math.min(units.length - 1, Math.floor(Math.log(bytes) / Math.log(1024)));
  const val = bytes / Math.pow(1024, i);
  return `${val >= 100 || i === 0 ? val.toFixed(0) : val.toFixed(1)} ${units[i]}`;
}

function ToolsSection(props: { client: CruxState; initial?: PolicyMode; global?: GlobalSettings; workspace?: { catalog: ToolCatalog; options: WorkspaceOption[]; busy: boolean; load: (option?: WorkspaceOption, value?: unknown) => Promise<void> } }) {
  const { client } = props;
  const [mode, setMode] = createSignal<PolicyMode>(props.initial ?? 'blocked_tools');
  const [filter, setFilter] = createSignal('');
  const globalMenu = () => props.global?.menu();
  const catalog = () => props.workspace?.catalog ?? globalMenu()?.tools;
  const option = () => props.workspace?.options.find(o => o.key === `options.${mode()}` && o.type === 'list');
  const loading = () => props.global?.busy() ?? props.workspace?.busy ?? false;
  const [saving, setBusy] = createSignal(false);
  const busy = () => saving() || loading() || Boolean(props.workspace && (props.workspace.busy || !option()?.editable));
  const error = () => props.global?.error();
  const load = () => props.workspace ? props.workspace.load() : props.global?.load();

  const activeList = createMemo<string[]>(() => {
    const list = props.workspace ? option()?.value : globalMenu()?.global[mode()];
    return Array.isArray(list) ? list : [];
  });

  const effectiveList = createMemo(() => {
    const cur = activeList();
    if (cur.length > 0) return cur;
    const c = catalog();
    if (!c) return [] as string[];
    if (mode() === 'default_active_tools') return c.default_baseline ?? [];
    return [];
  });

  async function saveList(next: string[]) {
    if (busy()) return;
    const clean = [...new Set(next.map(item => item.trim()).filter(Boolean))].sort();
    setBusy(true);
    try {
      if (props.workspace) return await props.workspace.load(option(), clean);
      await props.global?.load(`options.${mode()}`, clean);
    } finally {
      setBusy(false);
    }
  }

  function toggle(id: string) {
    const base = activeList().length === 0 && mode() === 'default_active_tools'
      ? [...(catalog()?.default_baseline ?? [])]
      : [...activeList()];
    if (base.includes(id)) void saveList(base.filter(item => item !== id));
    else void saveList([...base, id]);
  }

  const checked = createMemo(() => new Set(effectiveList()));
  const q = createMemo(() => filter().trim().toLowerCase());
  const groups = createMemo(() => catalog()?.groups.filter(g => !q() || `${g.Name} ${g.Summary} ${g.Members.join(' ')}`.toLowerCase().includes(q())) ?? []);
  const tools = createMemo(() => catalog()?.builtins.filter(t => !q() || `${t.Name} ${t.PrimaryGroup} ${t.Summary}`.toLowerCase().includes(q())) ?? []);
  const servers = createMemo(() => catalog()?.mcp_servers?.filter(s => !q() || `mcp__${s}__*`.toLowerCase().includes(q())) ?? []);
  const [inspecting, inspect] = createSignal('');
  const selectedGroup = () => catalog()?.groups.find(g => g.Name === inspecting());
  const selectedTool = () => catalog()?.builtins.find(t => t.Name === inspecting());
  createEffect(on([groups, tools], () => {
    if (!groups().some(g => g.Name === inspecting()) && !tools().some(t => t.Name === inspecting())) {
      inspect(groups()[0]?.Name ?? tools()[0]?.Name ?? '');
    }
  }));

  return <div class="settings-section">
    <div class="section-head"><div><h2>Tools</h2><p>{props.workspace ? (option()?.overridden ? `Workspace override · inherited: ${settingDisplay(option()?.inherited_value)}` : 'Inherited') : 'Global tool policies'}</p></div><button disabled={loading()} onClick={() => void load()}>Refresh</button></div>
    <div class="actions">
      <Show when={option()?.overridden}><button disabled={busy()} onClick={() => void props.workspace?.load(option())}>Restore inheritance</button></Show>
      <Segmented label="Tool policy list" value={mode()} onChange={setMode} options={[{ value: 'blocked_tools', label: 'Blacklist' }, { value: 'enabled_tools', label: 'Whitelist' }, { value: 'default_active_tools', label: 'Startup active' }]} />
    </div>
    <input type="search" aria-label="Filter tools" placeholder="Filter @groups or tools…" value={filter()} onInput={event => setFilter(event.currentTarget.value)} />
    <Show when={error()}><p class="form-error" role="alert">{error()}</p></Show>
    <Show when={catalog()} fallback={<p class="muted">{loading() ? 'Loading tool catalog…' : 'Tool catalog unavailable.'}</p>}>
      {data => <>
        <div class="policy-browser">
          <div class="policy-options">
        <div class="subhead"><h3>Tool Groups</h3></div>
        <div class="list"><For each={groups()}>{group =>
          <label class="check" classList={{ inspecting: inspecting() === group.Name }} onMouseEnter={() => inspect(group.Name)} onFocusIn={() => inspect(group.Name)}><input type="checkbox" disabled={busy()} checked={checked().has(group.Name)} onChange={() => toggle(group.Name)} /><span><strong>{group.Name}</strong> <small class="muted">{group.Summary}</small></span></label>
        }</For></div>
        <Show when={(data().mcp_servers ?? []).length > 0}>
          <div class="subhead"><h3>MCP Servers</h3></div>
          <div class="list"><For each={servers()}>{srv => {
            const pat = `mcp__${srv.replace(/[^a-zA-Z0-9_-]/g, '_').replace(/_{2,}/g, '_').replace(/^_+|_+$/g, '')}__*`;
            return <label class="check" classList={{ inspecting: inspecting() === pat }} onMouseEnter={() => inspect(pat)} onFocusIn={() => inspect(pat)}><input type="checkbox" disabled={busy()} checked={checked().has(pat)} onChange={() => toggle(pat)} /><span><strong>{pat}</strong></span></label>;
          }}</For></div>
        </Show>
        <div class="subhead"><h3>Individual Tools</h3></div>
        <div class="list"><For each={tools()}>{tool =>
          <label class="check" classList={{ inspecting: inspecting() === tool.Name }} onMouseEnter={() => inspect(tool.Name)} onFocusIn={() => inspect(tool.Name)}><input type="checkbox" disabled={busy()} checked={checked().has(tool.Name)} onChange={() => toggle(tool.Name)} /><span><strong>{tool.Name}</strong> <small class="muted">{tool.Summary}</small></span></label>
        }</For></div>
        <div class="actions">
          <Show when={mode() === 'default_active_tools'}><button disabled={busy()} onClick={() => void saveList([])}>Reset 14-tool default</button><button disabled={busy()} onClick={() => void saveList(['*'])}>Enable all (*)</button></Show>
          <button disabled={busy() || activeList().length === 0} onClick={() => void saveList([])}>Clear list</button>
        </div>
          </div>
          <aside class="policy-detail">
            <h3>{inspecting() || 'Tool policy'}</h3>
            <p>{selectedGroup()?.Summary || selectedTool()?.Summary || (inspecting() ? 'Matches tools from this MCP server.' : '')}</p>
            <Show when={selectedGroup()}>{group => <p>Members: {group().Members.join(', ')}</p>}</Show>
            <Show when={selectedTool()}>{tool => <p>Group: {tool().PrimaryGroup} · {tool().DefaultActive ? 'Active by default' : 'Inactive by default'}</p>}</Show>
            <p class="muted">{props.workspace ? 'Workspace' : 'Global'} · {mode() === 'blocked_tools' ? 'Blocked tools take precedence over the whitelist.' : mode() === 'enabled_tools' ? 'Limit available tools to matching entries.' : 'Choose tools available at startup.'}</p>
          </aside>
        </div>
      </>}
    </Show>
  </div>;
}

function StorageSection(props: { client: CruxState }) {
  const { client } = props;
  const [data, setData] = createSignal<any>();
  const [loading, setLoading] = createSignal(false);
  const [running, setRunning] = createSignal(false);
  const [error, setError] = createSignal('');
  const [status, setStatus] = createSignal('');

  let read: AbortController | undefined;
  let disposed = false;
  onCleanup(() => { disposed = true; read?.abort(); });
  async function load(configOnly = false) {
    if (disposed || !client.state.connected || !client.api.workspace) return;
    read?.abort();
    const request = read = new AbortController();
    setLoading(true); setError('');
    try {
      const path = client.api.route('/storage') + (configOnly ? '?config_only=1' : '');
      const result = await client.api.request<any>(path, 'GET', undefined, request.signal);
      if (!request.signal.aborted) setData(configOnly ? { ...data(), config: result.config } : result);
    } catch (reason) {
      if (!request.signal.aborted) setError(errorText(reason));
    } finally {
      if (!request.signal.aborted) setLoading(false);
    }
  }
  async function runCleanup() {
    setRunning(true); setError(''); setStatus('');
    try {
      const resp = await client.api.request<any>(client.api.route('/storage/cleanup'), 'POST');
      setStatus(`Removed ${resp.result.files_removed} file(s), freed ${formatBytes(resp.result.bytes_freed)}.`);
      await load();
    } catch (reason) {
      setError(errorText(reason));
    } finally {
      setRunning(false);
    }
  }
  createEffect(on([() => client.state.workspace?.id, () => client.state.workspace?.connection_name, () => client.state.connected], () => {
    read?.abort(); setData(undefined); setLoading(false); setStatus(''); void load();
  }));
  return <div class="settings-section">
    <div class="section-head"><div><h2>Storage &amp; Auto-Cleanup</h2><p>Centralized user storage usage and retention settings.</p></div><button disabled={loading()} onClick={() => void load()}>Refresh</button></div>
    <Show when={error()}><p class="form-error" role="alert">{error()}</p></Show>
    <Show when={status()}><p role="status">{status()}</p></Show>
    <Show when={data()} fallback={<p class="muted">{loading() ? 'Inspecting disk usage…' : 'Storage data unavailable.'}</p>}>
      {info => <>
        <Row title="Auto-cleanup on startup" detail="Prune expired logs, tasks, snapshots, and traffic DBs when Crux starts.">
          <Switch label="Enable automatic storage cleanup" checked={Boolean(info().config?.enabled)} onChange={val => client.attempt(async () => { await setConfig(client, 0, 'options.storage_cleanup.enabled', val); await load(true); })} />
        </Row>
        <For each={[
          ['max_total_size_mb', 'Disposable size cap', 'MiB. Oldest files are removed first. 0 disables the cap.'],
          ['task_retention_days', 'Task files retention'],
          ['traffic_retention_days', 'Traffic database retention'],
          ['snapshot_retention_days', 'Rewind snapshot retention'],
          ['log_retention_days', 'Log retention'],
          ['archived_session_prune_days', 'Archived conversation retention', 'Permanently delete archived conversations older than this many days. 0 keeps them indefinitely.'],
        ]}>{([key, title, detail]) => <NumberSetting client={client} title={title} detail={detail ?? 'Days to keep files. 0 disables age-based cleanup.'} keyPath={`options.storage_cleanup.${key}`} value={info().config[key]} refresh={() => load(true)} />}</For>
        <dl class="meta wide">
          <dt>Total usage</dt><dd>{formatBytes(info().report?.TotalBytes ?? info().report?.total_bytes ?? 0)}</dd>
          <dt>Workspaces tracked</dt><dd>{info().report?.WorkspaceCount ?? info().report?.workspace_count ?? 0}</dd>
          <dt>Conversations</dt><dd>{formatBytes(info().report?.ConversationsBytes ?? info().report?.conversations_bytes ?? 0)}</dd>
          <dt>Tasks</dt><dd>{formatBytes(info().report?.TasksBytes ?? info().report?.tasks_bytes ?? 0)}</dd>
          <dt>Traffic DBs</dt><dd>{formatBytes(info().report?.TrafficBytes ?? info().report?.traffic_bytes ?? 0)}</dd>
          <dt>Snapshots</dt><dd>{formatBytes(info().report?.SnapshotsBytes ?? info().report?.snapshots_bytes ?? 0)}</dd>
          <dt>Logs</dt><dd>{formatBytes(info().report?.LogsBytes ?? info().report?.logs_bytes ?? 0)}</dd>
        </dl>
        <div class="actions"><button class="primary" disabled={running()} onClick={() => void runCleanup()}>{running() ? 'Cleaning up…' : 'Run cleanup now'}</button></div>
      </>}
    </Show>
  </div>;
}

function StatsSection(props: { client: CruxState }) {
  const { client } = props;
  const [scope, setScope] = createSignal<'workspace' | 'all'>('workspace');
  const [data, setData] = createSignal<any>();
  const [loading, setLoading] = createSignal(false);
  const [error, setError] = createSignal('');

  let read: AbortController | undefined;
  onCleanup(() => read?.abort());
  async function load() {
    read?.abort();
    setLoading(false); setError('');
    if (!client.state.connected || !client.api.workspace) return;
    const request = read = new AbortController();
    setLoading(true);
    try {
      const result = await client.api.request<any>(`${client.api.route('/stats')}?scope=${scope()}`, 'GET', undefined, request.signal);
      if (!request.signal.aborted) setData(result);
    } catch (reason) {
      if (!request.signal.aborted) setError(errorText(reason));
    } finally {
      if (!request.signal.aborted) setLoading(false);
    }
  }
  createEffect(on([() => client.state.workspace?.id, () => client.state.workspace?.connection_name, () => client.state.connected, scope], () => {
    setData(undefined); void load();
  }));
  return <div class="settings-section">
    <div class="section-head"><div><h2>Usage Statistics</h2><p>Session, token, cost, model, and tool counts.</p></div><div class="actions"><Segmented label="Stats scope" value={scope()} onChange={setScope} options={[{ value: 'workspace', label: 'Current workspace' }, { value: 'all', label: 'All workspaces' }]} /><button disabled={loading()} onClick={() => void load()}>Refresh</button></div></div>
    <Show when={error()}><p class="form-error" role="alert">{error()}</p></Show>
    <Show when={data()} fallback={<p class="muted">{loading() ? 'Loading stats…' : 'Statistics unavailable.'}</p>}>
      {st => <>
        <dl class="meta wide">
          <dt>Sessions</dt><dd>{st().Total?.TotalSessions ?? st().total?.total_sessions ?? 0}</dd>
          <dt>Messages</dt><dd>{st().Total?.TotalMessages ?? st().total?.total_messages ?? 0}</dd>
          <dt>Total tokens</dt><dd>{st().Total?.TotalTokens ?? st().total?.total_tokens ?? 0}</dd>
          <dt>Estimated cost</dt><dd>${Number(st().Total?.TotalCost ?? st().total?.total_cost ?? 0).toFixed(4)}</dd>
        </dl>
        <Show when={(st().UsageByModel ?? st().usage_by_model ?? []).length > 0}>
          <div class="subhead"><h3>Top Models</h3></div>
          <div class="list"><For each={(st().UsageByModel ?? st().usage_by_model ?? []).slice(0, 8)}>{(m: any) =>
            <div class="row"><span>{m.Provider ?? m.provider}/{m.Model ?? m.model}</span><span class="muted">{m.MessageCount ?? m.message_count} msgs</span></div>
          }</For></div>
        </Show>
        <Show when={(st().ToolUsage ?? st().tool_usage ?? []).length > 0}>
          <div class="subhead"><h3>Top Tools</h3></div>
          <div class="list"><For each={(st().ToolUsage ?? st().tool_usage ?? []).slice(0, 8)}>{(t: any) =>
            <div class="row"><span>{t.ToolName ?? t.tool_name}</span><span class="muted">{t.CallCount ?? t.call_count} calls</span></div>
          }</For></div>
        </Show>
      </>}
    </Show>
  </div>;
}

export function Settings(props: { client: CruxState; updates?: Updates; close: () => void; section: SettingsSection; workspaces: JSX.Element; children: JSX.Element }) {
  const [section, setSection] = createSignal<SettingsSection>(props.section);
  const [toolMode, setToolMode] = createSignal<PolicyMode>('blocked_tools');
  const workspace = () => !sections.some(item => item.id === section());
  const global = globalPreferences(props.client, () => ['behavior', 'context', 'tools'].includes(section()));
  return <Modal title={workspace() ? 'Workspace Settings' : 'Global Settings'} close={props.close} size="large" class="settings">
    <Show when={!workspace()} fallback={<WorkspaceSection client={props.client} initial={section()} close={props.close} />}>
      <SettingsLayout<SettingsSection> items={sections} selected={section()} select={setSection}>
        <Show when={section() === 'models'}><ModelsSection client={props.client} open={setSection} /></Show>
        <Show when={section() === 'behavior'}><BehaviorSection client={props.client} updates={props.updates} global={global} tools={mode => { setToolMode(mode); setSection('tools'); }} /></Show>
        <Show when={section() === 'tools'}><ToolsSection client={props.client} global={global} initial={toolMode()} /></Show>
        <Show when={section() === 'context'}><ContextSection client={props.client} global={global} /></Show>
        <Show when={section() === 'instructions'}><InstructionsSection client={props.client} /></Show>
        <Show when={section() === 'studio'}><ProviderStudio client={props.client} accounts={() => setSection('providers')} models={() => setSection('models')} /></Show>
        <Show when={section() === 'providers'}><ProvidersSettings client={props.client} /></Show>
        <Show when={section() === 'daemon'}><HostSettings client={props.client} pairing={false} /></Show>
        <Show when={section() === 'pairing'}><HostSettings client={props.client} pairing /></Show>
        <Show when={section() === 'memory'}><MemorySettings client={props.client} /></Show>
        <Show when={section() === 'servers'}><RemoteServers client={props.client} close={props.close} /></Show>
        <Show when={section() === 'workspaces'}>{props.workspaces}</Show>
        <Show when={section() === 'errors'}>{props.children}</Show>
        <Show when={section() === 'agents'}><AgentsSection client={props.client} /></Show>
        <Show when={section() === 'storage'}><StorageSection client={props.client} /></Show>
        <Show when={section() === 'stats'}><StatsSection client={props.client} /></Show>
        <Show when={section() === 'about'}><AboutSection client={props.client} /></Show>
      </SettingsLayout>
    </Show>
  </Modal>;
}
