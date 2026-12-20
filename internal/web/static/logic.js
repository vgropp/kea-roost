// The logic of the interface that needs no page: it formats and compares values. Kept
// apart from app.js so that Node.js can test it, see internal/web/jstest.

export const DATE_LOCALE = 'de-DE';

// Sort key of an IPv6 address: all eight groups written out, so text order is address order.
export function ip6Key(ip) {
  if (!ip) return '';
  const address = ip.split('/')[0];
  const [head, tail = ''] = address.split('::');
  const first = head ? head.split(':') : [];
  const last = tail ? tail.split(':') : [];
  const groups = address.includes('::') ? [...first, ...Array(Math.max(0, 8 - first.length - last.length)).fill('0'), ...last] : first;
  return groups.map(g => g.padStart(4, '0')).join('');
}

export function ipKey(ip) {
  return (ip || '').split('.').reduce((n, part) => n * 256 + Number(part), 0);
}

export function fmtDuration(sec) {
  if (sec === null || sec === undefined) return '–';
  if (sec <= 0) return '0s';
  const d = Math.floor(sec / 86400), hr = Math.floor(sec / 3600) % 24;
  const m = Math.floor(sec / 60) % 60, s = sec % 60;
  if (d) return `${d}d ${hr}h`;
  if (hr) return `${hr}h ${m}m`;
  if (m) return `${m}m ${s}s`;
  return `${s}s`;
}

export function fmtTime(t) {
  return t ? new Date(t).toLocaleString(DATE_LOCALE).replace(', ', ' ') : '–';
}

export function fmtShort(t) {
  return new Date(t).toLocaleString(DATE_LOCALE, { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit' }).replace(', ', ' ');
}

export function fmtCount(n) {
  return n === null || n === undefined ? '–' : n.toLocaleString(undefined);
}

export function fmtAge(t) {
  return fmtDuration(Math.floor((Date.now() - new Date(t).getTime()) / 1000)) + ' ago';
}

// Age of a device's last ARP packet. "current" allows for missing a few runs of
// an active scan of the monitor.
const SEEN_CURRENT = 15 * 60e3;
const SEEN_RECENT = 86400e3;

export function seenState(row) {
  const age = Date.now() - new Date(row.lastSeen).getTime();
  if (age < SEEN_CURRENT) return { key: 'current', kind: 'ok', label: 'current' };
  if (age < SEEN_RECENT) return { key: 'recent', kind: 'neutral', label: 'recent' };
  return { key: 'stale', kind: 'warn', label: 'stale' };
}

// shownName drops the dot a client puts at the end of its FQDN.
export function shownName(name) {
  return (name || '').replace(/\.$/, '') || '–';
}

// suggestedName turns the name a client sent into one for a reservation. A client that
// sends its FQDN ends it with a dot, which nobody types when looking a device up.
export function suggestedName(name) {
  return (name || '').trim().replace(/[^a-zA-Z0-9_.-]+/g, '-').replace(/^[-.]+|[-.]+$/g, '');
}

export function searchLink(page, text) {
  return `#/${page}?q=${encodeURIComponent(text)}`;
}

export function splitList(text) {
  return text.split(',').map(v => v.trim()).filter(Boolean);
}

// bootTexts lists what a reservation or class sets for booting from the network.
export function bootTexts(b) {
  return [['next-server', b?.nextServer], ['boot-file-name', b?.bootFileName], ['server-hostname', b?.serverHostname]]
    .filter(([, value]) => value).map(([name, value]) => `${name}=${value}`);
}

export function optionTexts(options) {
  return options.map(o => `${o.name || o.code}=${o.data}`);
}

// settingTexts lists everything a class or reservation sets.
export function settingTexts(c) {
  return [...bootTexts(c.boot), ...optionTexts(c.options)];
}

// optionSource is the level an option of a subnet comes from, such as global.
export function optionSource(s, name) {
  return s.options.find(o => o.name === name)?.source || '';
}

export function severityWord(severity) {
  return { info: 'note', ok: 'ok', warn: 'warning', crit: 'problem' }[severity] || severity;
}

export function checkLabel(c) {
  return c.server ? `${c.server}: ${c.name}` : c.name;
}
