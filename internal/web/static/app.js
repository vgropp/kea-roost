import {
  DATE_LOCALE, ip6Key, ipKey, fmtDuration, fmtTime, fmtShort, fmtCount, fmtAge, seenState, shownName,
  suggestedName, searchLink, splitList, bootTexts, optionTexts, settingTexts, optionSource, severityWord, checkLabel,
} from './logic.js';

// Hostnames and option values originate from DHCP clients. All text therefore
// goes through textContent; this file must never assign innerHTML.
/**
 * Builds an element. Children become text nodes or are appended as they are; no
 * string is ever parsed as HTML.
 * @template {keyof HTMLElementTagNameMap} K
 * @param {K} tag
 * @param {Record<string, any>} [attrs]
 * @param {...any} children
 * @returns {HTMLElementTagNameMap[K]}
 */
function h(tag, attrs, ...children) {
  const el = /** @type {any} */ (document.createElement(tag));
  for (const [k, v] of Object.entries(attrs || {})) {
    if (v === undefined || v === null || v === false) continue;
    if (k.startsWith('on')) el.addEventListener(k.slice(2), v);
    else if (k === 'class') el.className = v;
    else if (k === 'value') el.value = v;
    else if (k === 'checked' || k === 'disabled' || k === 'required' || k === 'selected') el[k] = true;
    else el.setAttribute(k, v);
  }
  for (const c of children.flat(Infinity)) {
    if (c === null || c === undefined || c === false) continue;
    el.append(c);
  }
  return el;
}

const view = document.getElementById('view');
const dialog = /** @type {HTMLDialogElement} */ (document.getElementById('dialog'));
let dialogGeneration = 0;
let meta = { writable: false, serverName: '' };
// the single sign-on provider, if Kea Roost has one
let ssoInfo = null;

const AUTH_PATHS = ['session', 'login', 'login/totp', 'setup', 'logout'];

async function api(method, path, body) {
  const res = await fetch('api/' + path, {
    method,
    headers: body ? { 'Content-Type': 'application/json' } : {},
    body: body ? JSON.stringify(body) : undefined,
  });
  // an ended session leads back to the login, wherever it happens
  if (res.status === 401 && !AUTH_PATHS.includes(path)) {
    location.reload();
    throw new Error('login required');
  }
  const text = await res.text();
  let data = null;
  try { data = text ? JSON.parse(text) : null; } catch { /* non-JSON error page */ }
  if (data && data.status && data.steps) return data; // change result, also on failure
  if (!res.ok) {
    throw Object.assign(new Error((data && data.error) || `HTTP ${res.status}`), { problems: data && data.problems });
  }
  return data;
}

function state(kind, text) {
  return h('span', { class: 'state ' + kind }, text);
}

function notes(list) {
  if (!list || !list.length) return null;
  return h('div', { class: 'notes' }, list.map(w => h('div', { class: 'note ' + w.severity },
    (w.severity === 'crit' ? 'Error: ' : 'Warning: ') + w.message)));
}

function errorNote(err) {
  return h('div', { class: 'notes' }, h('div', { class: 'note crit' }, 'Error: ' + err.message));
}

// problemNotes lists what the server refused, one note per problem.
function problemNotes(err) {
  return h('div', { class: 'notes' }, (err.problems || [err.message]).map(p => h('div', { class: 'note crit' }, p)));
}

// confirmReload asks before a change that reloads whole configurations with
// config-set, and runs it. back returns to the form with what was entered.
function confirmReload({ title, warning, details, back, label, busy, wait, path, body, reload }) {
  const error = h('div');
  const backButton = h('button', { onclick: back }, 'Back');
  // the buttons say that it takes a while and cannot start it twice
  const apply = h('button', { class: 'danger solid', onclick: async () => {
    backButton.disabled = apply.disabled = true;
    apply.textContent = busy;
    error.replaceChildren(wait ? h('p', { class: 'muted' }, wait) : '');
    try {
      showResult(await api('PUT', path, body), reload);
    } catch (err) {
      error.replaceChildren(problemNotes(err));
      backButton.disabled = apply.disabled = false;
      apply.textContent = label;
    }
  } }, label);
  // nothing is applied before the operator has read what config-set does
  showDialog(h('h2', {}, title),
    h('div', { class: 'notes' }, h('div', { class: 'note warn' }, warning), details.map(n => h('div', { class: 'note' }, n))),
    error,
    h('div', { class: 'dialog-actions' }, backButton, apply));
}

// Table with search, filters and sorting. Data stays in the browser, so typing
// does not trigger a lease4-get-all on every key press.
// A clipped cell opens on click: the whole value shows and is selected, ready to
// copy. Links inside keep working.
function openClipped(event) {
  if (event.target.closest('a')) return;
  const cell = event.currentTarget;
  if (!cell.classList.toggle('open')) return;
  getSelection().selectAllChildren(cell.querySelector('.value') || cell);
}

/** @param {DataTableOptions} options */
function dataTable({ columns, search, filters = [], empty, initialSort, actions = [], params = new URLSearchParams(), rowClass, plain, pageSize }) {
  const sort = { key: initialSort, dir: 1 };
  const query = { text: (params.get('q') || '').toLowerCase() };
  const filterValues = Object.fromEntries(filters.map(f => [f.key, params.get(f.key) ?? f.default ?? '']));
  let rows = [];
  let page = 0;

  const count = h('span', { class: 'count' });
  const pager = h('div', { class: 'pager' });
  const head = h('thead');
  const body = h('tbody');
  const filterEls = filters.map(f => {
    const select = h('select', { 'aria-label': f.label, onchange: () => { filterValues[f.key] = select.value; page = 0; draw(); } });
    return { def: f, select };
  });
  const input = h('input', {
    class: 'grow', type: 'search', placeholder: search, 'aria-label': search, value: params.get('q') || '',
    oninput: () => { query.text = input.value.trim().toLowerCase(); page = 0; draw(); },
  });

  function sortValue(col, row) {
    return col.sort ? col.sort(row) : (row[col.key] ?? '');
  }

  function draw() {
    let list = rows.filter(row => {
      if (query.text && !columns.some(c => c.search && String(c.search(row) ?? '').toLowerCase().includes(query.text))) return false;
      return filters.every(f => !filterValues[f.key] || f.match(row, filterValues[f.key]));
    });
    const col = columns.find(c => c.key === sort.key);
    if (col) {
      list = list.toSorted((a, b) => {
        const x = sortValue(col, a), y = sortValue(col, b);
        const cmp = typeof x === 'number' && typeof y === 'number' ? x - y : String(x).localeCompare(String(y), undefined, { numeric: true });
        return cmp * sort.dir;
      });
    }
    head.replaceChildren(h('tr', {}, columns.map(c => h('th', {
      class: c.noSort ? '' : 'sortable',
      'aria-sort': c.key === sort.key ? (sort.dir > 0 ? 'ascending' : 'descending') : undefined,
      onclick: c.noSort ? undefined : () => {
        sort.dir = sort.key === c.key ? -sort.dir : 1;
        sort.key = c.key;
        page = 0;
        draw();
      },
    }, c.label + (c.key === sort.key ? (sort.dir > 0 ? ' ▲' : ' ▼') : ''))), actions.length ? h('th', {}) : null));
    const pages = pageSize ? Math.max(Math.ceil(list.length / pageSize), 1) : 1;
    page = Math.min(page, pages - 1);
    const shown = pageSize ? list.slice(page * pageSize, (page + 1) * pageSize) : list;
    const turn = (label, target, enabled) => h('button', { class: 'small', disabled: enabled ? undefined : '', onclick: () => { page = target; draw(); } }, label);
    pager.replaceChildren(...(pages > 1 ? [turn('Previous', page - 1, page > 0), h('span', { class: 'count' }, `Page ${page + 1} of ${pages}`), turn('Next', page + 1, page < pages - 1)] : []));
    const cells = shown.map(row => h('tr', { class: rowClass?.(row) },
      columns.map(c => h('td', { class: c.class || '', onclick: c.class?.includes('clip') ? openClipped : null }, c.render ? c.render(row) : (row[c.key] || '–'))),
      actions.length ? h('td', { class: 'actions' }, actions.map(a => a(row))) : null));
    body.replaceChildren(...(cells.length ? cells
      : [h('tr', {}, h('td', { colspan: columns.length + 1, class: 'empty' }, rows.length ? 'No matches' : empty))]));
    count.textContent = `${list.length} / ${rows.length}`;
  }

  return {
    el: h('div', {},
      plain ? null : h('div', { class: 'toolbar' }, input, filterEls.map(f => f.select), count),
      h('div', { class: 'panel table-wrap' }, h('table', {}, head, body)),
      pager),
    setRows(next) {
      rows = next;
      for (const { def, select } of filterEls) {
        const current = filterValues[def.key];
        select.replaceChildren(h('option', { value: '' }, def.label), ...def.options(rows).map(o => h('option', { value: o.value }, o.label)));
        select.value = def.options(rows).some(o => o.value === current) ? current : '';
        filterValues[def.key] = select.value;
      }
      draw();
    },
  };
}

// Periodic reload of a page; the interval is shared between pages.
let timer = null;
function stopRefresh() { clearInterval(timer); timer = null; }

function refreshControls(load) {
  const saved = localStorage.getItem('refresh') || '30';
  const schedule = sec => {
    stopRefresh();
    if (Number(sec) > 0) {
      timer = setInterval(() => { if (!dialog.open && !document.hidden) load(); }, sec * 1000);
    }
  };
  const select = h('select', {
    'aria-label': 'Refresh automatically',
    onchange: () => { localStorage.setItem('refresh', select.value); schedule(select.value); },
  }, [['0', 'Auto: off'], ['10', 'Auto: 10 s'], ['30', 'Auto: 30 s'], ['60', 'Auto: 60 s'], ['300', 'Auto: 5 min']]
    .map(([value, label]) => h('option', { value }, label)));
  select.value = saved;
  schedule(saved);
  return [select, h('button', { onclick: load }, 'Refresh')];
}

// The client popup closes on a click next to it. Only one that also started there
// counts, so that selecting text inside can end anywhere.
function outsideDialog(event) {
  const r = dialog.getBoundingClientRect();
  return event.clientX < r.left || event.clientX > r.right || event.clientY < r.top || event.clientY > r.bottom;
}
let pressedOutside = false;
dialog.addEventListener('mousedown', event => { pressedOutside = outsideDialog(event); });
dialog.addEventListener('click', event => {
  if (dialog.classList.contains('wide') && pressedOutside && outsideDialog(event)) closeDialog();
});

function closeDialog() { dialogGeneration++; dialog.close(); dialog.replaceChildren(); dialog.classList.remove('wide'); }

function showDialog(...content) {
  dialogGeneration++;
  dialog.classList.remove('wide');
  dialog.replaceChildren(...content.filter(Boolean));
  if (!dialog.open) dialog.showModal();
}

function confirmDialog(title, text, label, action) {
  const error = h('div');
  const button = h('button', {
    class: 'danger solid',
    onclick: async () => {
      button.disabled = true;
      try {
        await action();
      } catch (err) {
        error.replaceChildren(errorNote(err));
        button.disabled = false;
      }
    },
  }, label);
  showDialog(h('h2', {}, title), h('p', {}, text), error,
    h('div', { class: 'dialog-actions' }, h('button', { onclick: closeDialog }, 'Cancel'), button));
}

// Shows the outcome of a change. Anything but "ok" keeps the dialog open, lists
// each step and offers the only follow-up that is safe: repeating config-write.
function showResult(res, reload) {
  const title = { ok: 'Change succeeded', failed: 'Change failed', partial: 'Change only partially applied' }[res.status];
  const kind = { ok: 'ok', failed: 'crit', partial: 'crit' }[res.status];
  const persistFailed = res.steps.some(s => s.name.includes('config-write') && !s.ok);
  const stepList = h('ul', { class: 'steps' }, res.steps.map(s => h('li', {},
    state(s.ok ? 'ok' : 'crit', s.name),
    s.message ? h('span', { class: 'detail' }, s.message) : null)));
  const warnings = res.warnings.map(w => h('div', { class: 'note warn' }, 'Note: ' + w));
  showDialog(
    h('h2', {}, title),
    h('div', { class: 'notes' }, h('div', { class: 'note ' + kind }, res.message), warnings),
    stepList,
    res.backup ? h('p', { class: 'muted' }, 'Backup: ' + res.backup) : null,
    h('div', { class: 'dialog-actions' },
      persistFailed ? h('button', {
        class: 'primary',
        onclick: async () => {
          try {
            showResult(await api('POST', 'config/write'), reload);
          } catch (err) {
            dialog.append(errorNote(err));
          }
        },
      }, 'Save again') : null,
      h('button', { onclick: () => { closeDialog(); reload(); } }, 'Close')));
}

const pages = {};

pages.dashboard = () => {
  const body = h('div', {});
  const load = async () => {
    let d;
    try {
      d = await api('GET', 'dashboard');
    } catch (err) {
      body.replaceChildren(errorNote(err));
      return;
    }
    updateChip(d.server);
    const ha = d.ha[0];
    body.replaceChildren(...[
      notes(d.warnings),
      h('div', { class: 'tiles' },
        tile('Server', d.server.reachable ? state('ok', 'reachable') : state('crit', 'unreachable'), d.server.name),
        tile('Kea version', d.server.version || '–', d.server.uptime ? 'Uptime ' + fmtDuration(d.server.uptime) : ''),
        tile('HA state', ha ? state(d.ha[0].severity, ha['ha-servers'].local.state) : state('neutral', d.server.reachable ? 'no HA' : 'unknown'),
          ha ? ha['ha-servers'].local.role : '', '#/servers'),
        tile('Active leases', fmtCount(d.activeLeases), [d.totalLeases != null ? `${fmtCount(d.totalLeases)} total` : '', d.dhcp6?.activeLeases != null ? `${fmtCount(d.dhcp6.activeLeases)} IPv6` : ''].filter(Boolean).join(' · '), '#/leases'),
        tile('Reservations', fmtCount(d.reservations), '', '#/reservations'),
        tile('Subnets', fmtCount(d.subnetCount), '', '#/subnets'),
        tile('Last contact', d.server.lastContact ? h('span', { title: d.server.url }, new Date(d.server.lastContact).toLocaleTimeString(DATE_LOCALE)) : '–')),
      d.servers.length || d.servers6.length ? h('h2', {}, 'Servers') : null,
      d.servers.length || d.servers6.length ? serverOverview([...d.servers, ...d.servers6]) : null,
      d.recentLeases.length ? h('h2', {}, 'Recent leases') : null,
      d.recentLeases.length ? recentLeases(d.recentLeases, load) : null,
      d.recentLeases6.length ? h('h2', {}, 'Recent IPv6 leases') : null,
      d.recentLeases6.length ? recentLeases6(d.recentLeases6, load) : null,
      h('h2', {}, 'Pool utilization'),
      h('div', { class: 'panel pad' }, d.subnets.length || d.subnets6.length
        ? [...d.subnets.map(s => meterRow(s.subnet, s.assigned, s.total, s.percent, '#/subnets')),
          ...d.subnets6.map(s => meterRow(s.subnet, s.assigned, bigCount(s.total), s.percent, '#/subnets?v=6'))]
        : h('div', { class: 'empty' }, d.server.reachable ? 'No subnets' : 'No data')),
    ].filter(Boolean));
  };
  view.replaceChildren(h('div', { class: 'page-head' }, h('h1', {}, 'Dashboard'), refreshControls(load)), body);
  load();
};

// The dashboard shows when a lease was last renewed, and leaves out the subnet,
// which the address tells, and the expiry time, which Remaining shows on hover,
// so that its tables fit a usual screen. The lease pages show all of it.
/** @param {Column[]} columns */
function dashboardColumns(columns) {
  const shown = columns.filter(c => !['subnet', 'subnetId', 'expires'].includes(c.key));
  const before = shown.findIndex(c => c.key === 'wifi');
  shown.splice(before < 0 ? shown.length : before, 0, {
    key: 'started', label: 'Last contact', class: 'mono', sort: r => -new Date(r.started).getTime(),
    render: r => h('span', { title: fmtTime(r.started) }, fmtAge(r.started)),
  });
  return shown;
}

function recentLeases(leases, reload) {
  const notice = h('div');
  const table = dataTable({ columns: dashboardColumns(leaseColumns()), plain: true, empty: 'No leases', actions: leaseActions(reload, notice) });
  table.setRows(leases);
  return h('div', {}, notice, table.el);
}

function recentLeases6(leases, reload) {
  const notice = h('div');
  const table = dataTable({ columns: dashboardColumns(lease6Columns()), plain: true, empty: 'No IPv6 leases', actions: lease6Actions(reload, notice) });
  table.setRows(leases);
  return h('div', {}, notice, table.el);
}

// IPv6 pools can hold more addresses than a number keeps exactly; those stay text.
function bigCount(text) {
  return Number.isSafeInteger(Number(text)) ? Number(text) : text;
}

function tile(label, value, sub, href) {
  return h(href ? 'a' : 'div', { class: 'tile', href }, h('div', { class: 'label' }, label), h('div', { class: 'value' }, value),
    sub ? h('div', { class: 'sub' }, sub) : null);
}

function meterRow(name, assigned, total, percent, href) {
  const fill = h('div', {});
  fill.style.width = Math.min(percent ?? 0, 100) + '%';
  const title = percent == null ? 'no statistics' : `${assigned} of ${total} addresses assigned`;
  return h('div', { class: 'meter-row', title },
    h('div', { class: 'name' }, href ? h('a', { href }, name) : name),
    h('div', { class: 'meter' }, fill),
    h('div', { class: 'num' }, percent == null ? 'no statistics' : `${fmtCount(assigned)} / ${fmtCount(total)} · ${percent.toFixed(0)} %`));
}

const leaseStateKind = { active: 'ok', expired: 'neutral', released: 'neutral', declined: 'warn', registered: 'ok' };

/** @returns {Column[]} */
function leaseColumns() {
  return [
      { key: 'ipAddress', label: 'IP', class: 'mono', sort: r => ipKey(r.ipAddress), search: r => r.ipAddress, render: r => clientLink(r.ipAddress) },
      { key: 'hwAddress', label: 'MAC', class: 'mono', search: r => `${r.hwAddress} ${r.vendor || ''}`, render: r => macCell(r.hwAddress, r.vendor) },
      { key: 'clientId', label: 'Client-ID', class: 'mono clip', search: r => r.clientId, render: r => clientIdCell(r.clientId, r.hwAddress) },
      {
        key: 'hostname', label: 'Hostname', search: r => r.hostname,
        render: r => [shownName(r.hostname), r.new ? ' ' : null, r.new ? h('span', { class: 'tag', title: 'First seen on the network within the last day' }, 'new') : null],
      },
      {
        key: 'reservation', label: 'Reservation', class: 'mono wrap', sort: r => r.reservation?.ipAddress ? ipKey(r.reservation.ipAddress) : -1,
        search: r => `${r.reservation?.hostname ?? ''} ${(r.reservation?.classes ?? []).join(' ')}`,
        render: reservationCell,
      },
      { key: 'wifi', label: 'AP', class: 'mono', search: r => `${r.wifi?.accessPoint ?? ''} ${r.wifi?.interface ?? ''}`, sort: r => r.wifi?.accessPoint ?? '', render: r => whereCell(r.wifi, false) },
      { key: 'subnetId', label: 'Subnet', class: 'mono', render: r => String(r.subnetId) },
      { key: 'state', label: 'Status', render: r => state(leaseStateKind[r.state] || 'warn', r.state) },
      { key: 'expires', label: 'Expires', class: 'mono', render: r => h('span', { title: fmtTime(r.expires) }, fmtShort(r.expires)) },
      { key: 'remaining', label: 'Remaining', class: 'mono', render: r => h('span', { title: fmtTime(r.expires) }, fmtDuration(r.remaining)) },
  ];
}

function leaseActions(reload, notice) {
  return meta.writable ? [r => r.reservation || !(r.hwAddress || r.clientId) ? null : h('button', {
      class: 'small',
      title: 'Create a reservation from this lease',
      onclick: async () => {
        try {
          await reserveLease(r, reload);
        } catch (err) {
          notice.replaceChildren(errorNote(err));
        }
      },
    }, 'Reserve'), r => h('button', {
      class: 'small danger',
      onclick: () => confirmDialog('Delete lease', `Really delete lease ${r.ipAddress} (${r.hostname || r.hwAddress})?`, 'Delete', async () => {
        await api('DELETE', 'leases/' + encodeURIComponent(r.ipAddress));
        closeDialog();
        reload();
      }),
    }, 'Delete')] : [];
}

pages.leases = params => {
  if (showV6(params)) return leases6Page(params);
  const notice = h('div');
  const table = dataTable({
    params,
    search: 'Search IP, MAC, vendor or hostname',
    empty: 'No leases',
    initialSort: 'ipAddress',
    filters: [
      {
        key: 'subnet', label: 'All subnets',
        options: rows => [...new Map(rows.map(r => [r.subnetId, r.subnet || `Subnet ${r.subnetId}`]))].sort(([a], [b]) => a - b).map(([id, label]) => ({ value: String(id), label })),
        match: (r, v) => String(r.subnetId) === v,
      },
      {
        key: 'state', label: 'All states',
        options: () => [{ value: 'active', label: 'Active only' }, { value: 'inactive', label: 'Expired only' }],
        match: (r, v) => r.active === (v === 'active'),
      },
    ],
    columns: leaseColumns(),
    actions: leaseActions(() => load(), notice),
  });
  const load = async () => {
    try {
      const list = await api('GET', 'leases');
      table.setRows(list.leases);
      notice.replaceChildren(...[notes(list.warnings)].filter(Boolean));
    } catch (err) {
      notice.replaceChildren(errorNote(err));
    }
  };
  view.replaceChildren(h('div', { class: 'page-head' }, h('h1', {}, 'Leases'), familySwitch('leases', false), refreshControls(load)), notice, table.el);
  load();
};

// A client-id of type 1 is only the MAC again; one of type 255 holds the DUID the
// client also uses for IPv6 (RFC 4361).
function clientIdCell(id, mac) {
  if (!id) return '–';
  const value = h('span', { class: 'value', title: id }, id);
  if (mac && id.toLowerCase() === `01:${mac.toLowerCase()}`) return [h('span', { class: 'tag', title: 'Type 1: the MAC of the client' }, 'MAC'), ' ', value];
  if (id.toLowerCase().startsWith('ff:')) return [h('span', { class: 'tag', title: 'Type 255: IAID and DUID, as the client uses for IPv6' }, 'DUID'), ' ', value];
  return value;
}

// Opens the create dialog prefilled from a lease. Everything stays editable, so
// the client can be given a different address than the one it holds now.
async function reserveLease(lease, reload) {
  const [net, list] = await Promise.all([api('GET', 'subnets'), api('GET', 'reservations')]);
  const defaultGlobal = list.reservations.length > 0 && list.reservations.every(r => r.global);
  reservationDialog(net.subnets, null, reload, defaultGlobal, {
    identifierType: lease.hwAddress ? 'hw-address' : 'client-id',
    identifier: lease.hwAddress || lease.clientId,
    ipAddress: lease.ipAddress,
    hostname: suggestedName(lease.hostname),
  });
}

// Opens the client popup from any table.
function clientLink(id, content) {
  return h('a', {
    href: '#',
    class: 'client-link',
    title: 'Show everything about this client',
    onclick: event => { event.preventDefault(); clientDialog(id); },
  }, content ?? id);
}

// MAC address with its vendor as tooltip.
function macCell(mac, vendor) {
  if (!mac) return '–';
  const link = text => /^[0-9a-f]{2}([:-][0-9a-f]{2}){5}$/i.test(mac) ? clientLink(mac, text) : text;
  if (vendor?.startsWith('Private MAC')) {
    return [link(mac), ' ', h('span', { class: 'state neutral', title: vendor }, 'local')];
  }
  return link(vendor ? h('span', { class: 'vendor', title: vendor }, mac) : mac);
}

// Reservation column of leases and devices.
function reservationCell(row) {
  const r = row.reservation;
  if (!r) return '–';
  if (r.conflict) {
    return [h('span', { class: 'state crit', title: r.conflict }, 'MAC mismatch'), ' ',
      h('a', { href: searchLink('reservations', r.identifier), title: r.conflict }, r.hostname || r.identifier)];
  }
  // the name of the reservation, which the client does not necessarily send itself
  const other = r.ipAddress === row.ipAddress ? null : h('span', { class: 'muted' }, ` → ${r.ipAddress || r.identifier}`);
  return [h('a', { class: 'reservation-link', href: searchLink('reservations', r.identifier), title: `Reservation of ${r.identifier}` }, r.hostname || 'reserved'), other, classTags(r.classes)];
}

// Where a client is connected. full adds the signal to the cell.
function whereCell(w, full) {
  if (!w) return '–';
  const title = `${w.accessPoint}, ${w.interface}, ${w.signal} dBm, connected for ${fmtDuration(w.connectedTime)}, last packet ${fmtDuration(Math.floor(w.inactive / 1000))} ago`;
  const strength = [-80, -70, -60, -50].filter(level => w.signal >= level).length;
  const bars = h('span', { class: 'bars', 'aria-hidden': 'true' },
    [1, 2, 3, 4].map(bar => h('i', { class: bar <= strength ? 'on' : '' })));
  return h('span', { class: 'where', title }, bars, w.accessPoint, full ? ` ${w.signal}` : '');
}

// classPicker offers classes by name; read returns the checked ones in this order.
function classPicker(names, checked) {
  const boxes = names.map(name => h('input', { type: 'checkbox', 'aria-label': name, checked: checked.includes(name), 'data-name': name }));
  return {
    el: boxes.length ? h('div', { class: 'class-list' }, boxes.map(box => h('label', {}, box, box.dataset.name))) : null,
    read: () => boxes.filter(box => box.checked).map(box => box.dataset.name),
  };
}

// bootTag marks a reservation with its own boot settings.
function bootTag(b) {
  const texts = bootTexts(b);
  return texts.length ? h('span', { class: 'tag', title: texts.join('\n') }, 'PXE') : null;
}

// bootFields edits the boot settings of a reservation, class or subnet; extra is
// shown below them. Inherited values are placeholders: an empty field falls back to
// them.
function bootFields(b, inherited, ...extra) {
  const input = (key, example) => h('input', { class: 'mono-input', value: b?.[key] || '', placeholder: inherited?.[key] ? `inherited: ${inherited[key]}` : example });
  const server = input('nextServer', '192.0.2.5');
  const file = input('bootFileName', 'pxelinux.0');
  const name = input('serverHostname', 'rarely needed');
  return {
    el: h('details', { class: 'boot-fields', open: bootTexts(b).length + bootTexts(inherited).length > 0 }, h('summary', {}, 'Network boot (PXE)'),
      h('div', { class: 'field-row' }, field('TFTP server (next-server)', server), field('Boot file (boot-file-name)', file)),
      field('Server name (server-hostname)', name), extra),
    read: () => ({ nextServer: server.value.trim(), bootFileName: file.value.trim(), serverHostname: name.value.trim() }),
  };
}

// Tests for the clients of a network boot class. Option 93 is the architecture,
// 60 the vendor class and 77 the user class, which iPXE sets.
const BOOT_TESTS = [
  ['Any PXE client', "substring(option[60].hex,0,9) == 'PXEClient'"],
  ['PXE with BIOS', 'option[93].hex == 0x0000'],
  ['PXE with UEFI, x64', 'option[93].hex == 0x0007 or option[93].hex == 0x0009'],
  ['PXE with UEFI, ARM64', 'option[93].hex == 0x000b'],
  ['iPXE', "option[77].hex == 'iPXE'"],
];

// Options of each client class by name, for the tooltip of its tag.
let classOptions = new Map();

async function loadClassOptions() {
  try {
    const list = await api('GET', 'classes');
    classOptions = new Map(list.classes.map(c => [c.name, settingTexts(c).join('\n')]));
  } catch {
    // without the details a tag still shows the name
  }
}

function classTags(classes) {
  return (classes ?? []).flatMap(name => [' ', h('a', { class: 'tag', href: '#/classes', title: classOptions.get(name) }, name)]);
}

function reservationPath(r) {
  return ['reservations', r.subnetId, r.identifierType, r.identifier].map(encodeURIComponent).join('/');
}

// sourceTag marks where a reservation comes from, once Kea Roost knows both
// sources. An entry of the configuration file works in Kea but is not changed
// here, so the tag says why.
function sourceTag(source) {
  if (source === 'config') {
    return [' ', h('span', { class: 'tag', title: 'Reservation of the Kea configuration file: Kea lets it win over the host database, and Kea Roost never writes that file here' }, 'config')];
  }
  if (source === 'database') {
    return [' ', h('span', { class: 'tag', title: 'Reservation in the host database of Kea' }, 'database')];
  }
  return null;
}

// readOnlyRow says that a reservation is shown but cannot be changed here.
function readOnlyRow(row) {
  return row.source === 'config';
}

function field(label, control) {
  return h('div', { class: 'field' }, h('label', {}, label, control));
}

// Each row of an editable list knows how to read its inputs.
const rowReaders = new WeakMap();

function readRows(list) {
  return [...list.children].map(row => rowReaders.get(row)());
}

function optionRow(list, opt, names) {
  const name = h('input', { class: 'mono-input', placeholder: 'Name, e.g. ntp-servers', 'aria-label': 'Option name', value: opt.name || '', disabled: !opt.name && !!opt.code, list: names });
  const data = h('input', { class: 'mono-input', placeholder: 'Value', 'aria-label': 'Option value', value: opt.data || '' });
  const row = h('div', { class: 'option-row' }, name, data, h('button', { type: 'button', class: 'small', onclick: () => row.remove() }, '×'));
  rowReaders.set(row, () => ({ name: name.value.trim(), code: opt.code || 0, data: data.value }));
  list.append(row);
}

async function reservationDialog(subnets, existing, reload, defaultGlobal, prefill) {
  const available = (await api('GET', 'classes').catch(() => ({ classes: [] }))).classes;
  const editing = !!existing;
  const r = existing || { identifierType: 'hw-address', options: [], ...prefill };
  const subnet = h('select', { disabled: editing, 'aria-label': 'Subnet' },
    subnets.map(s => h('option', { value: s.id }, `${s.id} – ${s.subnet}`)), h('option', { value: 0 }, '0 – global'));
  subnet.value = r.subnetId ?? (defaultGlobal ? 0 : subnets[0]?.id ?? 0);
  const idType = h('select', {},
    ['hw-address', 'client-id', 'duid', 'circuit-id', 'flex-id'].map(t => h('option', { value: t }, t)));
  idType.value = r.identifierType;
  const identifier = h('input', { class: 'mono-input', required: true, value: r.identifier || '', placeholder: 'aa:bb:cc:dd:ee:ff' });
  const ip = h('input', { class: 'mono-input', value: r.ipAddress || '', placeholder: '192.0.2.10' });
  const hostname = h('input', { class: 'mono-input', value: r.hostname || '' });
  const comment = h('input', { value: r.comment || '' });
  const classes = classPicker(available.map(c => c.name), r.classes || []);
  const options = h('div', {});
  (r.options || []).forEach(o => optionRow(options, o));
  const boot = bootFields(r.boot);
  const error = h('div');
  const save = h('button', { class: 'primary', type: 'submit' }, editing ? 'Save' : 'Create');

  const collect = () => ({
    subnetId: Number(subnet.value),
    identifierType: idType.value,
    identifier: identifier.value.trim(),
    ipAddress: ip.value.trim(),
    hostname: hostname.value.trim(),
    comment: comment.value.trim(),
    classes: classes.read(),
    options: readRows(options),
    boot: boot.read(),
  });
  const body = () => {
    const input = collect();
    return editing ? { ...input, newIdentifierType: input.identifierType, newIdentifier: input.identifier } : input;
  };
  const checkPath = editing ? reservationPath(r) + '/check' : 'reservations/check';
  // Shows what is known about the address while it is entered.
  const hints = h('div', { class: 'notes' });
  let hintTimer, hintRun = 0;
  const showHints = async () => {
    const run = ++hintRun;
    const address = ip.value.trim();
    let notices = [];
    if (address) {
      try {
        const check = await api('POST', checkPath, body());
        notices = [...check.warnings, ...check.hints].map(text => ({ text, kind: 'warn' }));
      } catch (err) {
        // a conflict of this address is the news, not the rest of a half filled form
        notices = (err.problems || []).filter(p => p.includes(address) && !p.startsWith('invalid')).map(text => ({ text, kind: 'crit' }));
      }
    }
    if (run === hintRun) hints.replaceChildren(...notices.map(n => h('div', { class: `note ${n.kind} hint` }, n.text)));
  };
  ip.addEventListener('input', () => {
    clearTimeout(hintTimer);
    hintTimer = setTimeout(showHints, 300);
  });
  const form = h('form', {
    onsubmit: async ev => {
      ev.preventDefault();
      save.disabled = true;
      error.replaceChildren();
      const payload = body();
      const apply = async () => showResult(editing
        ? await api('PUT', reservationPath(r), payload)
        : await api('POST', 'reservations', payload), reload);
      try {
        const check = await api('POST', checkPath, payload);
        if (check.warnings.length) {
          // nothing is applied before the operator has seen the consequences
          showDialog(h('h2', {}, 'Apply this change?'),
            h('div', { class: 'notes' }, check.warnings.map(w => h('div', { class: 'note warn' }, w))),
            h('div', { class: 'dialog-actions' },
              h('button', { onclick: closeDialog }, 'Cancel'),
              h('button', { class: 'danger solid', onclick: () => apply().catch(err => dialog.append(errorNote(err))) }, 'Apply anyway')));
          return;
        }
        await apply();
      } catch (err) {
        const list = err.problems || [err.message];
        error.replaceChildren(h('div', { class: 'notes' }, list.map(p => h('div', { class: 'note crit' }, p))));
        save.disabled = false;
      }
    },
  },
    h('h2', {}, editing ? 'Edit reservation' : 'Create reservation'),
    otherFamilyNote(existing?.ipv6 && ipv6Summary(existing.ipv6), `#/reservations?v=6&q=${encodeURIComponent(existing?.identifier ?? '')}`),
    h('div', { class: 'field-row' }, field('Subnet', subnet), field('Identifier type', idType)),
    field('Identifier', identifier),
    h('div', { class: 'field-row' }, field('IP address', ip), field('Hostname', hostname)),
    hints,
    field('Comment', comment),
    classes.el ? h('div', { class: 'field' }, h('label', {}, 'Client classes'), classes.el) : null,
    boot.el,
    h('div', { class: 'field' }, h('label', {}, 'DHCP options'), options,
      h('div', {}, h('button', { type: 'button', class: 'small', onclick: () => optionRow(options, {}) }, 'Add option'))),
    error,
    h('div', { class: 'dialog-actions' }, h('button', { type: 'button', onclick: closeDialog }, 'Cancel'), save));
  showDialog(form);
  showHints();
}

pages.reservations = params => {
  if (showV6(params)) return reservations6Page(params);
  const notice = h('div');
  // With KEA_RESERVATION_TARGET=database the configuration file stays as it is.
  const databaseNote = meta.reservationTarget === 'database'
    ? h('div', { class: 'note info' }, 'Reservations are read from and written to the host database of Kea. Those of the configuration file are listed as config and stay as they are: Kea lets them win over the database.')
    : null;
  let subnets = [];
  let allGlobal = false;
  // usable once the subnets are known, or the dialog would offer none
  const create = h('button', { class: 'primary', disabled: true, onclick: () => reservationDialog(subnets, null, load, allGlobal) }, 'New reservation');
  const table = dataTable({
    params,
    search: 'Search IP, MAC, vendor, hostname or comment',
    empty: 'No reservations',
    initialSort: 'ipAddress',
    filters: [{
      key: 'subnet', label: 'All subnets',
      options: rows => [...new Set(rows.map(r => r.subnet))].sort().map(v => ({ value: v, label: v })),
      match: (r, v) => r.subnet === v,
    }],
    columns: [
      {
        key: 'ipAddress', label: 'IP', class: 'mono', sort: r => ipKey(r.ipAddress), search: r => r.ipAddress,
        render: r => [r.ipAddress || '–', r.inPool ? ' ' : null, r.inPool ? h('span', { class: 'tag', title: 'Address is inside the dynamic pool' }, 'in pool') : null],
      },
      { key: 'identifier', label: 'Identifier', class: 'mono', search: r => `${r.identifier} ${r.vendor || ''}`, render: r => [r.identifierType === 'hw-address' ? null : h('span', { class: 'tag' }, r.identifierType), r.identifierType === 'hw-address' ? null : ' ', macCell(r.identifier, r.vendor)] },
      { key: 'hostname', label: 'Hostname', search: r => r.hostname },
      {
        key: 'lease', label: 'Lease', sort: r => r.lease?.remaining ?? -1,
        render: r => r.lease ? h('a', { href: searchLink('leases', r.lease.ipAddress), title: r.lease.hwAddress }, state(leaseStateKind[r.lease.state] || 'warn', `${r.lease.state} ${fmtDuration(r.lease.remaining)}`)) : '–',
      },
      { key: 'subnet', label: 'Subnet', class: 'mono', render: r => [r.subnet === 'global' ? null : r.subnet, r.global ? ' ' : null, r.global ? h('span', { class: 'tag', title: 'Global reservation (subnet ID 0)' }, 'global') : null, sourceTag(r.source)] },
      {
        key: 'options', label: 'Options', class: 'mono', sort: r => settingTexts(r).length,
        search: r => [...r.options.map(o => o.name + ' ' + o.data), ...bootTexts(r.boot), bootTag(r.boot)?.textContent].join(' '),
        render: r => settingTexts(r).length
          ? [bootTag(r.boot), ' ', r.options.length ? h('span', { class: 'tag', title: optionTexts(r.options).join('\n') }, String(r.options.length)) : null]
          : '–',
      },
      { key: 'classes', label: 'Classes', search: r => r.classes.join(' '), sort: r => r.classes.join(' '), render: r => r.classes.length ? classTags(r.classes) : '–' },
      { key: 'comment', label: 'Comment', search: r => r.comment },
    ],
    actions: meta.writable ? [
      r => readOnlyRow(r) ? null : h('button', { class: 'small', onclick: () => reservationDialog(subnets, r, load) }, 'Edit'),
      r => readOnlyRow(r) ? null : h('button', {
        class: 'small danger',
        onclick: () => confirmDialog('Delete reservation', `Really delete reservation ${r.ipAddress || ''} (${r.hostname || r.identifier})?`, 'Delete',
          async () => showResult(await api('DELETE', reservationPath(r)), load)),
      }, 'Delete'),
    ] : [],
  });
  const load = async () => {
    try {
      const [list, net] = await Promise.all([api('GET', 'reservations'), api('GET', 'subnets')]);
      subnets = net.subnets;
      create.disabled = false;
      table.setRows(list.reservations);
      allGlobal = list.reservations.length > 0 && list.reservations.every(r => r.global);
      notice.replaceChildren(...[notes(list.warnings), databaseNote].filter(Boolean));
    } catch (err) {
      notice.replaceChildren(errorNote(err));
    }
  };
  view.replaceChildren(h('div', { class: 'page-head' }, h('h1', {}, 'Reservations'), familySwitch('reservations', false),
    meta.writable ? create : null,
    h('button', { onclick: load }, 'Refresh')), notice, table.el);
  load();
};

function disconnectDialog(r, reload) {
  confirmDialog('Disconnect WiFi client', `Disconnect ${r.hostname || r.hwAddress} from ${r.wifi.accessPoint}? It is not blocked and may reconnect at once.`, 'Disconnect', async () => {
    await api('POST', `wifi/${encodeURIComponent(r.hwAddress)}/disconnect`);
    closeDialog();
    reload();
  });
}

pages.devices = params => {
  const notice = h('div');
  const table = dataTable({
    params,
    search: 'Search IP, IPv6, MAC, vendor or name',
    empty: 'No devices',
    initialSort: 'lastSeen',
    rowClass: r => (seenState(r).key === 'stale' ? 'stale' : ''),
    filters: [{
      key: 'reserved', label: 'All', default: 'unreserved',
      options: () => [{ value: 'unreserved', label: 'Unreserved only' }, { value: 'reserved', label: 'Reserved only' }],
      // a conflict needs attention, so it never hides behind a reservation
      match: (r, v) => (r.reservation && !r.reservation.conflict ? 'reserved' : 'unreserved') === v,
    }, {
      // the windows include each other: seen within a day also covers the last 15 minutes
      key: 'seen', label: 'Any age',
      options: () => [
        { value: 'current', label: 'Current, last 15 min' },
        { value: 'recent', label: 'Current or recent, last day' },
        { value: 'stale', label: 'Stale, older than a day' },
      ],
      match: (r, v) => v === 'recent' ? seenState(r).key !== 'stale' : seenState(r).key === v,
    }],
    columns: [
      {
        key: 'ipAddress', label: 'IP', class: 'mono', sort: r => ipKey(r.ipAddress), search: r => `${r.ipAddress} ${r.subnet}`,
        render: r => [clientLink(r.ipAddress), r.inPool ? ' ' : null, r.inPool ? h('span', { class: 'tag', title: 'Address is inside the dynamic pool' }, 'in pool') : null],
      },
      { key: 'hwAddress', label: 'MAC', class: 'mono', search: r => `${r.hwAddress} ${r.vendor || ''}`, render: r => macCell(r.hwAddress, r.vendor) },
      {
        key: 'ipv6', label: 'IPv6', class: 'mono clip address6', search: r => r.ipv6.join(' '), sort: r => ip6Key(r.ipv6[0] || ''),
        // many of them are SLAAC addresses Kea does not know, so they are not links
        render: r => r.ipv6.length ? h('span', { class: 'value', title: r.ipv6.join('\n') }, r.ipv6.join(', ')) : '–',
      },
      { key: 'hostname', label: 'DNS name', search: r => r.hostname },
      {
        key: 'lease', label: 'Lease', sort: r => r.lease?.remaining ?? -1,
        render: r => r.lease ? h('a', { href: searchLink('leases', r.ipAddress) }, state(leaseStateKind[r.lease.state] || 'warn', r.lease.state)) : '–',
      },
      {
        key: 'reservation', label: 'Reservation', class: 'mono wrap', sort: r => r.reservation ? 1 : 0,
        search: r => (r.reservation?.classes ?? []).join(' '),
        render: reservationCell,
      },
      { key: 'wifi', label: 'Where', class: 'mono', search: r => `${r.wifi?.accessPoint ?? ''} ${r.wifi?.interface ?? ''}`, sort: r => r.wifi?.accessPoint ?? '', render: r => whereCell(r.wifi, true) },
      { key: 'subnet', label: 'Subnet', class: 'mono' },
      {
        key: 'seen', label: 'Seen', sort: r => ['current', 'recent', 'stale'].indexOf(seenState(r).key),
        render: r => { const s = seenState(r); return state(s.kind, s.label); },
      },
      { key: 'lastSeen', label: 'Last seen', class: 'mono', sort: r => -new Date(r.lastSeen).getTime(), render: r => h('span', { title: fmtTime(r.lastSeen) }, fmtAge(r.lastSeen)) },
      { key: 'firstSeen', label: 'First seen', class: 'mono', sort: r => r.firstSeen ? new Date(r.firstSeen).getTime() : 0, render: r => r.firstSeen ? h('span', { title: fmtTime(r.firstSeen) }, fmtShort(r.firstSeen)) : '–' },
    ],
    actions: [r => r.wifi?.connected && meta.disconnect ? h('button', {
      class: 'small',
      title: 'Take the device off its access point; it may reconnect at once',
      onclick: () => disconnectDialog(r, load),
    }, 'Disconnect') : null, ...(meta.writable ? [r => r.reservation ? null : h('button', {
      class: 'small',
      title: 'Create a reservation for this device',
      onclick: async () => {
        try {
          await reserveLease(r, load);
        } catch (err) {
          notice.replaceChildren(errorNote(err));
        }
      },
    }, 'Reserve')] : [])],
  });
  const load = async () => {
    try {
      const list = await api('GET', 'devices');
      table.setRows(list.devices);
      notice.replaceChildren(...[notes(list.warnings)].filter(Boolean));
    } catch (err) {
      notice.replaceChildren(errorNote(err));
    }
  };
  view.replaceChildren(h('div', { class: 'page-head' }, h('h1', {}, 'Devices'), refreshControls(load)), notice, table.el);
  load();
};

// IPv6 is an addition to the IPv4 pages: a switch in their head, and only with a
// kea-dhcp6 configured.
function showV6(params) {
  return meta.dhcp6 && params?.get('v') === '6';
}

function familySwitch(page, v6) {
  if (!meta.dhcp6) return null;
  return h('div', { class: 'family-switch', role: 'group', 'aria-label': 'Address family' },
    h('a', { href: `#/${page}`, class: v6 ? '' : 'active', 'aria-current': v6 ? null : 'page' }, 'IPv4'),
    h('a', { href: `#/${page}?v=6`, class: v6 ? 'active' : '', 'aria-current': v6 ? 'page' : null }, 'IPv6'));
}

// The IPv4 reservation of the same MAC, which names an IPv6 client.
function deviceCell(device) {
  if (!device) return '–';
  return h('a', { href: searchLink('reservations', device.ipAddress), title: 'IPv4 reservation of the same MAC' },
    device.hostname || device.ipAddress, ' ', h('span', { class: 'muted mono' }, device.ipAddress));
}

function duidCell(duid) {
  return duid ? h('span', { class: 'value', title: duid }, duid) : '–';
}

/** @returns {Column[]} */
function lease6Columns() {
  return [
    {
      key: 'address', label: 'Address', class: 'mono', sort: r => ip6Key(r.address), search: r => r.address,
      render: r => r.prefix ? [client6Link(r.address, `${r.address}/${r.prefixLen}`), ' ', h('span', { class: 'tag', title: 'Delegated prefix' }, 'prefix')] : client6Link(r.address),
    },
    {
      key: 'hwAddress', label: 'MAC', class: 'mono', search: r => `${r.hwAddress || ''} ${r.vendor || ''}`,
      render: r => r.macSource ? h('span', { title: { duid: 'Read from the DUID', dhcpv4: 'From the IPv4 lease with the same DUID', network: 'Seen on the network with this address' }[r.macSource] }, macCell(r.hwAddress, r.vendor)) : macCell(r.hwAddress, r.vendor),
    },
    { key: 'duid', label: 'DUID', class: 'mono clip', search: r => r.duid, render: r => duidCell(r.duid) },
    { key: 'hostname', label: 'Hostname', search: r => r.hostname, render: r => shownName(r.hostname) },
    {
      key: 'device', label: 'IPv4 device', search: r => `${r.device?.hostname ?? ''} ${r.device?.ipAddress ?? ''}`,
      sort: r => r.device ? ipKey(r.device.ipAddress) : -1, render: r => deviceCell(r.device),
    },
    {
      key: 'reserved', label: 'Reservation', sort: r => r.reserved != null ? 1 : 0,
      render: r => r.reserved != null
        ? h('a', { class: 'reservation-link', href: `#/reservations?v=6&q=${encodeURIComponent(r.address)}`, title: `Reservation of ${r.duid}` }, r.reserved || 'reserved')
        : '–',
    },
    { key: 'wifi', label: 'AP', class: 'mono', search: r => `${r.wifi?.accessPoint ?? ''} ${r.wifi?.interface ?? ''}`, sort: r => r.wifi?.accessPoint ?? '', render: r => whereCell(r.wifi, false) },
    { key: 'subnet', label: 'Subnet', class: 'mono', render: r => r.subnet || String(r.subnetId) },
    {
      key: 'state', label: 'Status',
      render: r => r.state === 'registered'
        ? h('span', { title: 'The client chose this address itself (SLAAC) and reported it to Kea' }, state('ok', r.state))
        : state(leaseStateKind[r.state] || 'warn', r.state),
    },
    { key: 'expires', label: 'Expires', class: 'mono', render: r => h('span', { title: fmtTime(r.expires) }, fmtShort(r.expires)) },
    { key: 'remaining', label: 'Remaining', class: 'mono', render: r => h('span', { title: fmtTime(r.expires) }, fmtDuration(r.remaining)) },
  ];
}

function lease6Actions(reload, notice) {
  if (!meta.writable) return [];
  const reserve = r => r.reserved != null || r.prefix || !r.duid || r.state === 'registered' ? null : h('button', {
    class: 'small',
    title: 'Create a reservation from this lease',
    onclick: async () => {
      try {
        const net = await api('GET', 'dhcp6/subnets');
        reservation6Dialog(net.subnets, null, reload, {
          subnetId: r.subnetId, identifierType: 'duid', identifier: r.duid, addresses: [r.address],
          hostname: suggestedName(r.hostname || r.device?.hostname),
        });
      } catch (err) {
        notice.replaceChildren(errorNote(err));
      }
    },
  }, 'Reserve');
  const remove = r => h('button', {
    class: 'small danger',
    onclick: () => confirmDialog('Delete lease', `Really delete lease ${r.address}${r.prefix ? '/' + r.prefixLen : ''} (${r.hostname || r.duid})?`, 'Delete', async () => {
      await api('DELETE', `dhcp6/leases/${encodeURIComponent(r.address)}${r.prefix ? '?type=prefix' : ''}`);
      closeDialog();
      reload();
    }),
  }, 'Delete');
  return [reserve, remove];
}

function leases6Page(params) {
  const notice = h('div');
  const table = dataTable({
    params,
    search: 'Search address, MAC, DUID, vendor or hostname',
    empty: 'No IPv6 leases',
    initialSort: 'address',
    filters: [
      {
        key: 'state', label: 'All states',
        options: () => [{ value: 'active', label: 'Active only' }, { value: 'inactive', label: 'Expired only' }],
        match: (r, v) => r.active === (v === 'active'),
      },
      {
        key: 'type', label: 'All',
        options: () => [{ value: 'address', label: 'Addresses only' }, { value: 'prefix', label: 'Prefixes only' }],
        match: (r, v) => r.prefix === (v === 'prefix'),
      },
    ],
    columns: lease6Columns(),
    actions: lease6Actions(() => load(), notice),
  });
  const load = async () => {
    try {
      const list = await api('GET', 'dhcp6/leases');
      table.setRows(list.leases);
      notice.replaceChildren(...[notes(list.warnings)].filter(Boolean));
    } catch (err) {
      notice.replaceChildren(errorNote(err));
    }
  };
  view.replaceChildren(h('div', { class: 'page-head' }, h('h1', {}, 'Leases'), familySwitch('leases', true), refreshControls(load)), notice, table.el);
  load();
}

// The same device on the other address family, as a hint above a reservation form.
function otherFamilyNote(text, href) {
  if (!text) return null;
  return h('div', { class: 'note other-family' }, text, ' ', h('a', { href, onclick: closeDialog }, 'Show'));
}

function ipv6Summary(ref) {
  const parts = [];
  if (ref.reserved.length) parts.push(`reserved ${ref.reserved.join(', ')}`);
  if (ref.leased.length) parts.push(`active ${ref.leased.join(', ')}`);
  return parts.length ? `IPv6 of this MAC: ${parts.join('; ')}` : '';
}

// Create or edit an IPv6 reservation. Subnet and identifier name it and stay fixed
// when editing; prefill comes from a lease.
function reservation6Dialog(subnets, existing, reload, prefill = {}) {
  const r = existing || prefill;
  const subnet = h('select', { disabled: !!existing, 'aria-label': 'Subnet' },
    subnets.map(s => h('option', { value: String(s.id) }, `${s.subnet} (subnet ${s.id})`)));
  if (r.subnetId) subnet.value = String(r.subnetId);
  const idType = h('select', { disabled: !!existing }, h('option', { value: 'duid' }, 'DUID'), h('option', { value: 'hw-address' }, 'MAC address'));
  idType.value = r.identifierType || 'duid';
  const identifier = h('input', { class: 'mono-input', required: true, disabled: !!existing, value: r.identifier || '', placeholder: '00:04:… or 00:00:0c:…' });
  const addresses = h('input', { class: 'mono-input', value: (r.addresses || []).join(', '), placeholder: 'fd00:db8:1::10 or ::10' });
  const prefixes = h('input', { class: 'mono-input', value: (r.prefixes || []).join(', '), placeholder: 'fd00:db8:2:100::/56' });
  const hostname = h('input', { class: 'mono-input', value: r.hostname || '', placeholder: 'printer' });
  const comment = h('input', { value: r.comment || '' });
  const error = h('div');
  const save = h('button', { class: 'primary', type: 'submit' }, existing ? 'Save' : 'Create');
  const collect = () => ({
    subnetId: Number(subnet.value), identifierType: idType.value, identifier: identifier.value.trim(),
    addresses: addresses.value.split(/[\s,]+/).filter(a => a && a !== base), prefixes: prefixes.value.split(/[\s,]+/).filter(Boolean),
    hostname: hostname.value.trim(), comment: comment.value.trim(),
  });
  // where the pools are, and whether the address lies in one, while it is entered
  const pools = h('div', { class: 'field-note muted' });
  const hints = h('div', { class: 'notes' });
  // a new reservation starts with the prefix of its subnet, so only the end is
  // typed; "::20" is completed the same way when it is saved
  let base = '';
  const showPools = () => {
    const s = subnets.find(x => String(x.id) === subnet.value);
    pools.replaceChildren(s?.pools.length ? `Pools: ${s.pools.map(p => p.pool).join(', ')}. Addresses outside of them stay free for reservations.` : '');
    const next = s && s.subnet.split('/')[0].endsWith('::') ? s.subnet.split('/')[0] : '';
    if (!existing && (addresses.value === '' || addresses.value === base)) addresses.value = next;
    base = next;
  };
  let hintTimer, hintRun = 0;
  const showHints = async () => {
    const run = ++hintRun;
    let notices = [];
    // a check after the dialog closed would only cost Kea calls
    if (addresses.isConnected && addresses.value.trim() && addresses.value.trim() !== base) {
      try {
        const check = await api('POST', 'dhcp6/reservations/check', collect());
        notices = check.warnings.map(text => h('div', { class: 'note warn hint' }, text,
          check.suggestion ? [' ', h('button', {
            type: 'button', class: 'small',
            onclick: () => { addresses.value = check.suggestion; showHints(); },
          }, `Use ${check.suggestion}`)] : null));
      } catch {
        // an unfinished form has nothing to say yet
      }
    }
    if (run === hintRun) hints.replaceChildren(...notices);
  };
  const later = () => {
    clearTimeout(hintTimer);
    hintTimer = setTimeout(showHints, 300);
  };
  addresses.addEventListener('input', later);
  subnet.addEventListener('change', () => { showPools(); later(); });
  showPools();
  // the first check waits until the dialog is open
  later();
  showDialog(h('form', {
    onsubmit: async event => {
      event.preventDefault();
      save.disabled = true;
      error.replaceChildren();
      const body = collect();
      const path = existing
        ? `dhcp6/reservations/${existing.subnetId}/${encodeURIComponent(existing.identifierType)}/${encodeURIComponent(existing.identifier)}`
        : 'dhcp6/reservations';
      try {
        showResult(await api(existing ? 'PUT' : 'POST', path, body), reload);
      } catch (err) {
        error.replaceChildren(problemNotes(err));
        save.disabled = false;
      }
    },
  },
    h('h2', {}, existing ? 'Edit IPv6 reservation' : 'New IPv6 reservation'),
    otherFamilyNote(r.device && `IPv4: ${r.device.hostname || '–'} ${r.device.ipAddress}`, r.device && searchLink('reservations', r.device.ipAddress)),
    field('Subnet', subnet),
    h('div', { class: 'field-row' }, field('Identified by', idType), field('Identifier', identifier)),
    h('div', { class: 'field' }, h('label', {}, 'Addresses, separated by commas', addresses), pools),
    hints,
    field('Delegated prefixes, for a router', prefixes),
    field('DNS name', hostname),
    field('Comment', comment),
    error,
    h('div', { class: 'dialog-actions' }, h('button', { type: 'button', onclick: closeDialog }, 'Cancel'), save)));
}

function reservations6Page(params) {
  const notice = h('div');
  // With KEA_RESERVATION_TARGET=database the configuration file stays as it is.
  const databaseNote = meta.reservationTarget === 'database'
    ? h('div', { class: 'note info' }, 'IPv6 reservations are read from and written to the host database of kea-dhcp6. Those of the configuration file are listed as config and stay as they are.')
    : null;
  const table = dataTable({
    params,
    search: 'Search address, MAC, DUID, vendor or hostname',
    empty: 'No IPv6 reservations',
    initialSort: 'addresses',
    columns: [
      {
        key: 'addresses', label: 'Addresses', class: 'mono wrap', sort: r => ip6Key(r.addresses[0]),
        search: r => [...r.addresses, ...r.prefixes, ...r.leased].join(' '),
        render: r => r.addresses.length || r.prefixes.length ? [...r.addresses.flatMap((a, i) => [i ? ', ' : '', client6Link(a)]), ...r.prefixes.map(p => ', ' + p)] : '–',
      },
      {
        key: 'identifier', label: 'Identifier', class: 'mono clip', search: r => `${r.identifier} ${r.hwAddress || ''} ${r.vendor || ''}`,
        render: r => r.identifierType === 'hw-address' ? macCell(r.identifier, r.vendor) : [h('span', { class: 'tag' }, r.identifierType), ' ', duidCell(r.identifier)],
      },
      { key: 'hostname', label: 'DNS name', search: r => `${r.hostname} ${r.comment || ''}`, render: r => r.hostname || '–' },
      {
        key: 'device', label: 'IPv4 device', search: r => `${r.device?.hostname ?? ''} ${r.device?.ipAddress ?? ''}`,
        sort: r => r.device ? ipKey(r.device.ipAddress) : -1, render: r => deviceCell(r.device),
      },
      {
        key: 'leased', label: 'Lease', sort: r => r.leased.length,
        render: r => r.leased.length ? h('a', { href: `#/leases?v=6&q=${encodeURIComponent(r.identifier)}` }, state('ok', r.leased.join(', '))) : '–',
      },
      { key: 'subnet', label: 'Subnet', class: 'mono', render: r => [r.subnet || (r.subnetId ? String(r.subnetId) : 'global'), sourceTag(r.source)] },
    ],
    actions: meta.writable ? [
      r => readOnlyRow(r) ? null : h('button', { class: 'small', onclick: () => reservation6Dialog(subnets, r, load) }, 'Edit'),
      r => readOnlyRow(r) ? null : h('button', {
        class: 'small danger',
        onclick: () => confirmDialog('Delete reservation', `Really delete the reservation of ${r.hostname || r.identifier}?`, 'Delete', async () =>
          showResult(await api('DELETE', `dhcp6/reservations/${r.subnetId}/${encodeURIComponent(r.identifierType)}/${encodeURIComponent(r.identifier)}`), load)),
      }, 'Delete'),
    ] : [],
  });
  let subnets = [];
  const create6 = h('button', { class: 'primary', disabled: true, onclick: () => reservation6Dialog(subnets, null, load) }, 'New reservation');
  const load = async () => {
    try {
      const [list, net] = await Promise.all([api('GET', 'dhcp6/reservations'), api('GET', 'dhcp6/subnets')]);
      subnets = net.subnets;
      create6.disabled = false;
      table.setRows(list.reservations);
      notice.replaceChildren(...[notes(list.warnings), databaseNote].filter(Boolean));
    } catch (err) {
      notice.replaceChildren(errorNote(err));
    }
  };
  view.replaceChildren(h('div', { class: 'page-head' }, h('h1', {}, 'Reservations'), familySwitch('reservations', true),
    meta.writable ? create6 : null,
    h('button', { onclick: load }, 'Refresh')), notice, table.el);
  load();
}

// usedList lines up address, name and state in columns.
function usedList(used) {
  return h('ul', { class: 'used6' }, used.map(u => h('li', {},
    u.address.includes('/') ? h('span', { class: 'mono' }, u.address) : client6Link(u.address),
    h('span', { class: 'name', title: u.name || '' }, u.name || '–'),
    h('span', { class: 'legend' }, h('span', { class: `addr ${u.state}` }), ADDRESS_STATES[u.state]))));
}

// subnet6Map draws the pools of an IPv6 subnet. An address pool is far too large
// for a square per address, so a square stands for an equal share of it; a prefix
// pool gets a square per prefix it hands out.
function subnet6Map(m) {
  const detail = h('div', { class: 'addr-detail' });
  let active = null;
  const show = (button, title, used) => {
    active?.classList.remove('active');
    if (active === button) {
      active = null;
      detail.replaceChildren();
      return;
    }
    active = button;
    button.classList.add('active');
    detail.replaceChildren(h('div', { class: 'addr-detail-head' }, h('h3', {}, title)),
      used.length ? usedList(used) : h('p', { class: 'muted' }, 'Nothing used here'));
  };
  const square = (stateName, title, onclick) => {
    const button = h('button', { type: 'button', class: `addr ${stateName}`, title, 'aria-label': title });
    button.addEventListener('click', () => onclick(button));
    return button;
  };
  const legend = h('div', { class: 'legend-row' }, ['reserved', 'leased', 'free'].map(kind =>
    h('span', { class: 'legend' }, h('span', { class: `addr ${kind}` }), ADDRESS_STATES[kind])));
  const parts = [
    ...m.pools.map(p => h('div', { class: 'map6' },
      h('h3', {}, `Pool ${p.pool}`, ' ', h('span', { class: 'muted' }, `${fmtCount(p.used)} used of ${fmtCount(bigCount(p.size))} · a square holds ${fmtCount(bigCount(p.each))}`)),
      h('div', { class: 'addr-grid dense' }, p.blocks.map(b => {
        const title = `${b.first} – ${b.last}: ${b.used.length ? `${b.used.length} used` : 'free'}`;
        return square(b.state, title, button => show(button, `${b.first} – ${b.last}`, b.used));
      })))),
    ...m.pdPools.map(p => h('div', { class: 'map6' },
      h('h3', {}, `Prefix pool ${p.pool}`, ' ', h('span', { class: 'muted' }, p.tooLarge ? `${fmtCount(p.used)} used` : `${fmtCount(p.used)} of ${fmtCount(p.count)} prefixes used`)),
      p.prefixes.length ? h('div', { class: 'addr-grid dense' }, p.prefixes.map(c => {
        const title = [c.address, ADDRESS_STATES[c.state], c.name].filter(Boolean).join(' · ');
        return square(c.state, title, button => show(button, c.address, c.state === 'free' ? [] : [c]));
      })) : h('p', { class: 'muted' }, 'Too many prefixes to draw, and none used.'))),
    m.outside.length ? h('div', { class: 'map6' }, h('h3', {}, 'Outside of the pools'), usedList(m.outside)) : null,
    m.registered.length ? h('details', { class: 'map6' },
      h('summary', {}, `${fmtCount(m.registered.length)} addresses the clients chose themselves (SLAAC) and reported to Kea`),
      usedList(m.registered)) : null,
  ].filter(Boolean);
  if (!parts.length) return null;
  return h('div', { class: 'panel pad map6-panel' }, legend, ...parts, detail);
}

function subnet6Card(s, editable, reload) {
  const dl = (key, value) => [h('dt', {}, key), h('dd', {}, value)];
  return h('div', {},
    h('h2', {}, `Subnet ${s.id}`, meta.writable && editable && !s.sharedNetwork
      ? h('button', { class: 'small subnet-edit', onclick: () => subnetDialog(s, reload, true) }, 'Edit') : null),
    h('div', { class: 'panel pad' },
      h('div', { class: 'columns' },
        h('dl', { class: 'kv' },
          dl('Prefix', s.subnet),
          dl('Subnet ID', String(s.id)),
          s.sharedNetwork ? dl('Shared Network', s.sharedNetwork) : null,
          s.interface ? dl('Interface', s.interface) : null,
          dl('DNS', inheritable(s, 'dns-servers', s.dnsServers)),
          dl('Valid lifetime', s.validLifetime != null ? fmtDuration(s.validLifetime) : '–'),
          dl('Preferred lifetime', s.preferredLifetime != null ? fmtDuration(s.preferredLifetime) : '–'),
          dl('Active leases', h('a', { href: `#/leases?v=6&q=${encodeURIComponent(s.subnet)}` }, fmtCount(s.leases))),
          s.pdPools.length ? dl('Delegated prefixes', fmtCount(s.delegated)) : null,
          dl('Reservations', h('a', { href: '#/reservations?v=6' }, fmtCount(s.reservations))),
          s.options.filter(o => o.name !== 'dns-servers').map(o => dl(o.name || `Option ${o.code}`, o.data || '–'))),
        h('dl', { class: 'kv' },
          s.pools.length ? s.pools.map(p => dl('Pool', [p.pool, ' ', h('span', { class: 'muted' }, `${BigInt(p.size).toLocaleString(DATE_LOCALE)} addresses`)])) : dl('Pools', 'none'),
          s.pdPools.map(p => dl('Prefix pool', `${p.prefix}/${p.prefixLen}, each /${p.delegatedLen}`))))),
    s.map ? subnet6Map(s.map) : null);
}

function subnets6Page() {
  const body = h('div', {});
  const load = async () => {
    try {
      const list = await api('GET', 'dhcp6/subnets');
      body.replaceChildren(...[notes(list.warnings), globalOptionsPanel(true, load), ...list.subnets.map(s => subnet6Card(s, list.editable, load))].filter(Boolean));
      if (!list.subnets.length) body.append(h('div', { class: 'panel empty' }, 'No IPv6 subnets configured'));
    } catch (err) {
      body.replaceChildren(errorNote(err));
    }
  };
  view.replaceChildren(h('div', { class: 'page-head' }, h('h1', {}, 'Network'), familySwitch('subnets', true), h('button', { onclick: load }, 'Refresh')), body);
  load();
}

// The global options of a family. Kea has no command for them, so a change sends
// the whole configuration with config-set, which the dialog says before saving.
function globalOptionsPanel(v6, reload) {
  const path = v6 ? 'dhcp6/options/global' : 'options/global';
  const el = h('div', {}, h('p', { class: 'muted' }, 'Loading global options…'));
  api('GET', path).then(g => {
    const edit = meta.writable && !g.blockers.length
      ? h('button', { class: 'small subnet-edit global-edit', onclick: () => globalOptionsDialog(g, path, reload) }, 'Edit') : null;
    el.replaceChildren(
      h('h2', {}, 'Global options', edit),
      h('div', { class: 'panel pad' },
        g.options.length
          ? h('dl', { class: 'kv' }, g.options.flatMap(o => [h('dt', {}, o.name || `Option ${o.code}`), h('dd', { class: 'mono' }, o.data || '–')]))
          : h('p', { class: 'muted' }, 'None. Options set here apply to every client unless a client class, subnet, pool or reservation sets them.'),
        g.blockers.length ? h('div', { class: 'notes' }, g.blockers.map(b => h('div', { class: 'note warn' }, b))) : null));
  }).catch(err => el.replaceChildren(errorNote(err)));
  return el;
}

function globalOptionsDialog(g, path, reload) {
  const names = 'global-option-names';
  const list = h('div', {});
  g.options.forEach(o => optionRow(list, o, names));
  const save = h('button', { class: 'primary', type: 'submit' }, 'Save');
  showDialog(h('form', {
    onsubmit: event => {
      event.preventDefault();
      const body = { options: readRows(list).filter(o => o.name || o.code) };
      confirmReload({
        title: 'Reload the whole configuration?',
        warning: 'Kea has no command for global options, so Kea Roost sends the whole configuration with config-set, to the primary first and then to each peer. Each server reloads completely: it answers no DHCP request for a few seconds, and an HA pair synchronizes its leases again. Leases and reservations stay.',
        details: g.notes,
        back: () => globalOptionsDialog({ ...g, options: body.options }, path, reload),
        label: 'Reload and save', busy: 'Reloading the servers…',
        wait: 'Each server reloads in turn and Kea Roost waits for HA to settle, which can take a minute.',
        path, body, reload,
      });
    },
  },
    h('h2', {}, 'Edit global options'),
    h('p', { class: 'muted' }, 'A name Kea knows and its value, such as domain-name-servers and 192.0.2.53, 192.0.2.54. A client class, subnet, pool or reservation that sets the same option wins over it.'),
    h('datalist', { id: names }, g.suggestions.map(n => h('option', { value: n }))),
    list,
    h('div', {}, h('button', { type: 'button', class: 'small', onclick: () => optionRow(list, {}, names) }, 'Add option')),
    h('div', { class: 'dialog-actions' }, h('button', { type: 'button', onclick: closeDialog }, 'Cancel'), save)));
}

pages.subnets = params => {
  if (showV6(params)) return subnets6Page();
  const body = h('div', {});
  const load = async () => {
    try {
      const list = await api('GET', 'subnets');
      body.replaceChildren(...[notes(list.warnings), globalOptionsPanel(false, load), ...list.subnets.map(s => subnetCard(s, list.editable, load))].filter(Boolean));
      if (!list.subnets.length) body.append(h('div', { class: 'panel empty' }, 'No subnets configured'));
    } catch (err) {
      body.replaceChildren(errorNote(err));
    }
  };
  view.replaceChildren(h('div', { class: 'page-head' }, h('h1', {}, 'Network'), familySwitch('subnets', false), h('button', { onclick: load }, 'Refresh')), body);
  load();
};

function classDialog(existing, reload) {
  const name = h('input', { class: 'mono-input', required: true, disabled: !!existing, value: existing?.name || '' });
  const test = h('input', { class: 'mono-input', value: existing?.test || '', placeholder: "not member('direct-dns')" });
  const additional = h('input', { type: 'checkbox', checked: !!existing?.additional });
  const options = h('div', {});
  (existing?.options || [{}]).forEach(o => optionRow(options, o));
  const preset = h('select', {}, h('option', { value: '' }, 'Choose…'), BOOT_TESTS.map(([label, value]) => h('option', { value }, label)));
  const showPreset = () => { preset.value = BOOT_TESTS.some(([, value]) => value === test.value.trim()) ? test.value.trim() : ''; };
  showPreset();
  test.addEventListener('input', showPreset);
  preset.addEventListener('change', () => { if (preset.value) test.value = preset.value; });
  const boot = bootFields(existing?.boot, null, field('Fill in the test above for', preset),
    h('p', { class: 'muted' }, 'With a test, the class applies to every client that matches. For chosen devices, leave the test empty and tick the class in their reservations.'));
  const error = h('div');
  const save = h('button', { class: 'primary', type: 'submit' }, existing ? 'Save' : 'Create');
  showDialog(h('form', {
    onsubmit: async ev => {
      ev.preventDefault();
      save.disabled = true;
      error.replaceChildren();
      const body = { name: name.value.trim(), test: test.value.trim(), additional: additional.checked, options: readRows(options).filter(o => o.name || o.code || o.data), boot: boot.read() };
      try {
        showResult(existing
          ? await api('PUT', 'classes/' + encodeURIComponent(existing.name), body)
          : await api('POST', 'classes', body), reload);
      } catch (err) {
        error.replaceChildren(problemNotes(err));
        save.disabled = false;
      }
    },
  },
    h('h2', {}, existing ? `Edit class ${existing.name}` : 'Create class'),
    field('Name', name),
    field('Test (empty: only where assigned)', test),
    h('label', { class: 'check' }, additional, 'Supports subnets and pools (Kea: additional class)'),
    h('p', { class: 'muted' }, 'Reservations can use any class, with or without this. If the class has a test, it then only applies in the subnets and pools where you tick it, not in the whole network.'),
    boot.el,
    h('div', { class: 'field' }, h('label', {}, 'DHCP options'), options,
      h('div', {}, h('button', { type: 'button', class: 'small', onclick: () => optionRow(options, {}) }, 'Add option'))),
    error,
    h('div', { class: 'dialog-actions' }, h('button', { type: 'button', onclick: closeDialog }, 'Cancel'), save)));
}

pages.classes = params => {
  const notice = h('div');
  let editable = false;
  const table = dataTable({
    params,
    search: 'Search class or option',
    empty: 'No client classes',
    initialSort: 'name',
    columns: [
      {
        key: 'name', label: 'Class', class: 'mono', search: r => r.name,
        render: r => [r.name, r.additional ? [' ', h('span', { class: 'tag', title: 'Reservations can use it like any class, and it can be ticked in the edit form of a subnet. Kea calls it an additional class.' }, 'supports subnets and pools')] : null],
      },
      {
        key: 'options', label: 'Options', class: 'mono', noSort: true,
        search: r => settingTexts(r).join(' '),
        render: r => settingTexts(r).length ? settingTexts(r).map(text => h('div', {}, text)) : '–',
      },
      { key: 'test', label: 'Test', class: 'mono' },
      { key: 'reservations', label: 'Reservations', class: 'mono', render: r => h('a', { href: searchLink('reservations', r.name) }, String(r.reservations)) },
      { key: 'subnets', label: 'Subnets', class: 'mono', sort: r => r.subnets.length, render: r => r.subnets.length ? h('a', { href: '#/subnets' }, r.subnets.join(', ')) : '–' },
    ],
    actions: meta.writable ? [
      r => editable ? h('button', { class: 'small', onclick: () => classDialog(r, load) }, 'Edit') : null,
      r => editable && !r.reservations && !r.subnets.length ? h('button', {
        class: 'small danger',
        onclick: () => confirmDialog('Delete class', `Really delete class ${r.name}?`, 'Delete',
          async () => showResult(await api('DELETE', 'classes/' + encodeURIComponent(r.name)), load)),
      }, 'Delete') : null,
    ] : [],
  });
  const load = async () => {
    try {
      const list = await api('GET', 'classes');
      editable = list.editable;
      add.hidden = !editable;
      table.setRows(list.classes);
      notice.replaceChildren();
    } catch (err) {
      notice.replaceChildren(errorNote(err));
    }
  };
  const add = h('button', { class: 'primary', hidden: true, onclick: () => classDialog(null, load) }, 'New class');
  view.replaceChildren(h('div', { class: 'page-head' }, h('h1', {}, 'Client classes'), meta.writable ? add : null, h('button', { onclick: load }, 'Refresh')), notice, table.el);
  load();
};

// pdPoolRow edits one prefix pool: the prefix it splits and the length it hands out.
function pdPoolRow(list, p) {
  const prefix = h('input', { class: 'mono-input', placeholder: 'fd00:db8:2::/48', 'aria-label': 'Prefix', value: p ? `${p.prefix}/${p.prefixLen}` : '' });
  const delegated = h('input', { class: 'mono-input', type: 'number', min: '1', max: '128', placeholder: '56', 'aria-label': 'Delegated length', value: p?.delegatedLen ?? '' });
  const row = h('div', { class: 'pool-row pd-row' }, prefix, h('span', { class: 'muted' }, 'each /'), delegated,
    h('button', { type: 'button', class: 'small', onclick: () => row.remove() }, '×'));
  rowReaders.set(row, () => {
    const [address, length] = prefix.value.trim().split('/');
    return address ? { prefix: address, prefixLen: Number(length), delegatedLen: Number(delegated.value) } : null;
  });
  list.append(row);
}

// poolRow edits a pool. classNames are the additional classes it can list, none for
// IPv6.
function poolRow(list, value, v6, classNames = [], listed = []) {
  const input = h('input', { class: 'mono-input', placeholder: v6 ? 'fd00:db8:1::1000-fd00:db8:1::ffff' : '192.0.2.100-192.0.2.199', 'aria-label': 'Pool', value });
  const classes = classPicker(classNames, listed);
  const row = h('div', { class: 'pool-row' }, input, h('button', { type: 'button', class: 'small', onclick: () => row.remove() }, '×'),
    classes.el ? h('div', { class: 'pool-class-list' }, h('span', { class: 'muted' }, 'Classes only for this pool (Kea: additional classes)'), classes.el) : null);
  rowReaders.set(row, () => ({ pool: input.value.trim(), classes: classes.read() }));
  list.append(row);
}

// inheritable shows a value of a subnet and, when the subnet does not set it
// itself, where it comes from.
function inheritable(s, name, values) {
  const source = optionSource(s, name);
  const text = values && values.length ? values.join(', ') : '–';
  return source && source !== 'subnet' ? [text, ' ', h('span', { class: 'tag', title: `Not set in the subnet, inherited from the ${source} level` }, source)] : text;
}

// ownInput is a field for what the subnet sets itself; the inherited value is
// its placeholder, so that clearing the field falls back to it visibly.
function ownInput(s, name, values) {
  const source = optionSource(s, name);
  const own = source === 'subnet' ? values : [];
  const inherited = source && source !== 'subnet' ? `inherited from ${source}: ${values.join(', ')}` : '';
  return h('input', { class: 'mono-input', value: (own || []).join(', '), placeholder: inherited });
}

// classSetting names the additional classes of a subnet that set an option. The
// subnet's own value wins over them; without one they win over the global value.
function classSetting(s, name) {
  const own = optionSource(s, name) === 'subnet';
  return (s.additionalClasses ?? []).filter(c => c.options.some(o => o.name === name)).map(c => [' ',
    h('span', {
      class: own ? 'tag muted' : 'tag',
      title: own ? `Class ${c.name} sets it as well, but the subnet's own value wins` : `Class ${c.name} sets it for the clients it applies to`,
    }, (own ? 'hidden: class ' : 'class ') + c.name)]);
}

// subnetDialog edits a subnet of kea-dhcp4 or, with v6, of kea-dhcp6. IPv6 has no
// gateway option, but a preferred lifetime.
async function subnetDialog(s, reload, v6 = false) {
  const base = v6 ? 'dhcp6/subnets/' : 'subnets/';
  // additional classes exist for kea-dhcp4 only; without the class list the
  // field is left out and the subnet keeps its list
  const known = v6 ? null : (await api('GET', 'classes').catch(() => null))?.classes;
  // the listed classes come first and in their order, which Kea evaluates them in
  const pick = place => {
    const listed = place.additionalClasses?.map(c => c.name) ?? [];
    return [known ? [...listed, ...known.filter(c => c.additional && !listed.includes(c.name)).map(c => c.name)] : [], listed];
  };
  const additional = classPicker(...pick(s));
  const pools = h('div', {});
  const addPool = p => poolRow(pools, p.pool ?? '', v6, ...pick(p));
  s.pools.forEach(addPool);
  const gateways = ownInput(s, 'routers', s.gateways || []);
  const dns = ownInput(s, v6 ? 'dns-servers' : 'domain-name-servers', s.dnsServers || []);
  const lifetime = h('input', { class: 'mono-input', type: 'number', min: '1', value: s.validLifetime ?? '' });
  const preferred = h('input', { class: 'mono-input', type: 'number', min: '1', value: s.preferredLifetime ?? '' });
  const pdPools = h('div', {});
  (s.pdPools || []).forEach(p => pdPoolRow(pdPools, p));
  const boot = bootFields(s.boot, s.inheritedBoot,
    h('p', { class: 'muted' }, 'For every client of the subnet. A client class or reservation that sets the same field wins.'));
  const error = h('div');
  const save = h('button', { class: 'primary', type: 'submit' }, 'Save');
  const show = list => error.replaceChildren(h('div', { class: 'notes' }, list.map(p => h('div', { class: 'note crit' }, p))));
  const input = () => {
    const rows = readRows(pools).filter(p => p.pool);
    const common = { pools: rows.map(p => p.pool), dnsServers: splitList(dns.value), validLifetime: Number(lifetime.value) };
    return v6 ? {
      ...common,
      preferredLifetime: Number(preferred.value),
      pdPools: readRows(pdPools).filter(Boolean),
    } : {
      ...common,
      gateways: splitList(gateways.value),
      boot: boot.read(),
      ...(known ? { additionalClasses: additional.read(), poolClasses: Object.fromEntries(rows.map(p => [p.pool, p.classes])) } : {}),
    };
  };
  const apply = async body => showResult(await api('PUT', base + s.id, body), reload);
  const form = h('form', {
    onsubmit: async ev => {
      ev.preventDefault();
      save.disabled = true;
      error.replaceChildren();
      const body = input();
      try {
        const check = await api('POST', `${base}${s.id}/check`, body);
        if (!check.warnings.length) {
          await apply(body);
          return;
        }
        // nothing is applied before the operator has seen the consequences
        showDialog(h('h2', {}, 'Apply this change?'),
          h('div', { class: 'notes' }, check.warnings.map(w => h('div', { class: 'note warn' }, w))),
          h('div', { class: 'dialog-actions' },
            h('button', { onclick: closeDialog }, 'Cancel'),
            h('button', { class: 'danger solid', onclick: () => apply(body).catch(err => dialog.append(errorNote(err))) }, 'Apply anyway')));
      } catch (err) {
        show(err.problems || [err.message]);
        save.disabled = false;
      }
    },
  },
    h('h2', {}, `Edit subnet ${s.subnet}`),
    h('div', { class: 'field' }, h('label', {}, 'Pools'), pools,
      h('div', {}, h('button', { type: 'button', class: 'small', onclick: () => addPool({}) }, 'Add pool'))),
    v6 ? h('div', { class: 'field' }, h('label', {}, 'Prefix pools, for routers'), pdPools,
      h('div', {}, h('button', { type: 'button', class: 'small', onclick: () => pdPoolRow(pdPools) }, 'Add prefix pool'))) : null,
    v6 ? null : field('Gateway', gateways),
    field('DNS servers', dns),
    field(v6 ? 'Valid lifetime (seconds)' : 'Lease lifetime (seconds)', lifetime),
    v6 ? field('Preferred lifetime (seconds)', preferred) : null,
    additional.el ? h('div', { class: 'field' }, h('label', {}, 'Classes for the whole subnet (Kea: additional classes)'), additional.el) : null,
    known && !additional.el ? h('p', { class: 'muted no-classes' }, 'To choose a class here, such as for network boot, first tick "Supports subnets and pools" in the class, on the ',
      h('a', { href: '#/classes', onclick: closeDialog }, 'Classes page'), '.') : null,
    v6 ? null : boot.el,
    error,
    h('div', { class: 'dialog-actions' }, h('button', { type: 'button', onclick: closeDialog }, 'Cancel'), save));
  showDialog(form);
}

// bootSetting lists the network boot fields of a subnet and marks inherited ones.
function bootSetting(s) {
  const own = bootTexts(s.boot);
  return bootTexts({ ...s.inheritedBoot, ...s.boot }).map(text => h('div', { class: 'mono' }, text, own.includes(text) ? null
    : [' ', h('span', { class: 'tag', title: 'Not set in the subnet, inherited from the shared network or global level' }, 'inherited')]));
}

function subnetCard(s, editable, reload) {
  const bootRows = bootSetting(s);
  const dl = (key, value) => [h('dt', {}, key), h('dd', {}, value)];
  return h('div', {},
    h('h2', {}, `Subnet ${s.id}`, meta.writable && editable && !s.sharedNetwork
      ? h('button', { class: 'small subnet-edit', onclick: () => subnetDialog(s, reload) }, 'Edit') : null),
    h('div', { class: 'panel pad' },
      h('div', { class: 'columns' },
        h('dl', { class: 'kv' },
          dl('CIDR', s.subnet),
          dl('Subnet ID', String(s.id)),
          s.sharedNetwork ? dl('Shared Network', s.sharedNetwork) : null,
          dl('Gateway', inheritable(s, 'routers', s.gateways)),
          dl('DNS', [inheritable(s, 'domain-name-servers', s.dnsServers), classSetting(s, 'domain-name-servers')]),
          dl('Lease lifetime', s.validLifetime != null ? fmtDuration(s.validLifetime) : '–'),
          bootRows.length ? dl('Network boot', bootRows) : null,
          s.outsidePools != null ? dl('Leases outside pools', fmtCount(s.outsidePools)) : null,
          dl('Reservations', h('a', { href: `#/reservations?subnet=${encodeURIComponent(s.subnet)}` }, fmtCount(s.reservations))),
          s.declined ? dl('Declined', fmtCount(s.declined)) : null,
          s.additionalClasses?.length ? dl('Classes', s.additionalClasses.map(c => h('div', {},
            h('a', { class: 'tag', href: '#/classes', title: c.test ? 'Applies if the client matches ' + c.test : 'Applies to every client of the subnet' }, c.name),
            c.missing ? h('span', { class: 'state crit' }, 'missing') : ' ' + settingTexts(c).join(', ')))) : null,
          s.options.filter(o => !['routers', 'domain-name-servers'].includes(o.name)).map(o => dl(o.name || `Option ${o.code}`, o.data || '–'))),
        h('div', {}, s.pools.length
          ? s.pools.map(p => [meterRow(p.pool, p.assigned, p.total, p.percent),
            p.additionalClasses?.length ? h('div', { class: 'pool-classes muted' }, 'Classes of this pool:', p.additionalClasses.map(c => [' ',
              h('a', { class: 'tag', href: '#/classes', title: settingTexts(c).join('\n') }, c.name), c.missing ? h('span', { class: 'state crit' }, 'missing') : null])) : null])
          : h('div', { class: 'empty' }, 'No pools'))),
      addressMap(s)));
}

const ADDRESS_STATES = {
  reserved: 'Reserved', leased: 'Leased', registered: 'Chosen by the client', device: 'Seen on the network', gateway: 'Gateway', free: 'Free', network: 'Network or broadcast',
};

const SHOWN_RANGES = 8;

function rangeItems(ranges) {
  return h('ul', { class: 'free-ranges' }, ranges.map(r => h('li', {},
    h('span', { class: 'mono' }, r.first === r.last ? r.first : `${r.first} – ${r.last}`),
    h('span', { class: 'tag' }, fmtCount(r.count)))));
}

// The largest ranges first: they are what one looks for, the rest is mostly crumbs.
function freeRangeList(title, ranges) {
  const largest = ranges.toSorted((a, b) => b.count - a.count).slice(0, SHOWN_RANGES);
  return h('div', {}, h('h3', {}, title), ranges.length ? rangeItems(largest) : h('p', { class: 'muted' }, 'None'),
    ranges.length > SHOWN_RANGES ? h('details', { class: 'more-ranges' },
      h('summary', {}, `Show all ${fmtCount(ranges.length)} ranges`), rangeItems(ranges)) : null);
}

function addressCell(c, dense) {
  const label = dense ? '' : c.ip.split('.').at(-1);
  const title = [c.ip, ADDRESS_STATES[c.state], c.pool ? 'in pool' : null, c.name, c.mac].filter(Boolean).join(' · ');
  const attrs = { class: `addr ${c.state}${c.pool ? ' pool' : ''}`, title };
  if (c.state === 'free' || c.state === 'network' || c.state === 'gateway') return h('span', attrs, label);
  return h('a', { ...attrs, href: '#', onclick: event => { event.preventDefault(); clientDialog(c.mac || c.ip); } }, label);
}

function addressBlock(b, open) {
  const fill = h('div', {});
  const total = b.used + b.free;
  fill.style.width = (total ? b.used / total * 100 : 0) + '%';
  return h('button', { type: 'button', 'data-first': b.first, class: `addr-block${b.pool ? ' pool' : ''}`, title: `${b.first} – ${b.last}: ${b.used} used, ${b.free} free, ${b.pool} in a pool`, onclick: () => open(b) },
    h('div', { class: 'mono' }, b.first), h('div', { class: 'meter' }, fill), h('div', { class: 'muted' }, `${fmtCount(b.free)} free`));
}

// Loads apart from the card, so that a slow ARP monitor does not hold up the page.
function addressMap(s) {
  const el = h('div', { class: 'address-map' }, h('p', { class: 'muted' }, 'Loading address map…'));
  api('GET', `subnets/${s.id}/map`).then(m => {
    if (m.tooLarge) {
      el.replaceChildren(h('p', { class: 'muted' }, 'This subnet is too large for an address map.'));
      return;
    }
    const dense = m.cells.length > 256;
    const detail = h('div', { class: 'addr-detail' });
    let shown = null;
    const openBlock = async b => {
      // a slower answer must not replace the block clicked after it
      shown = b.first;
      for (const block of el.querySelectorAll('.addr-block')) block.classList.toggle('active', block.getAttribute('data-first') === b.first);
      detail.replaceChildren(h('p', { class: 'muted' }, 'Loading…'));
      try {
        const zoomed = await api('GET', `subnets/${s.id}/map?block=${encodeURIComponent(b.first)}`);
        if (shown !== b.first) return;
        detail.replaceChildren(h('div', { class: 'addr-detail-head' }, h('h3', {}, `${b.first} – ${b.last}`),
          h('button', { class: 'small', onclick: () => { shown = null; detail.replaceChildren(); el.querySelector('.addr-block.active')?.classList.remove('active'); } }, 'Close')),
        h('div', { class: 'addr-grid' }, zoomed.cells.map(c => addressCell(c, false))));
      } catch (err) {
        if (shown === b.first) detail.replaceChildren(errorNote(err));
      }
    };
    const suffix = m.incomplete ? ' (incomplete)' : '';
    const legend = ['reserved', 'leased', 'device', 'gateway', 'free'].map(kind => h('span', { class: 'legend' },
      h('span', { class: `addr ${kind}` }), `${ADDRESS_STATES[kind]}: ${fmtCount(m.counts[kind] || 0)}`));
    el.replaceChildren(...[
      h('h3', {}, 'Addresses'),
      notes(m.warnings.map(message => ({ severity: 'warn', message }))),
      h('div', { class: 'legend-row' }, legend, h('span', { class: 'legend' }, h('span', { class: 'addr free pool' }), 'Pool')),
      m.cells.length ? h('div', { class: `addr-grid${dense ? ' dense' : ''}` }, m.cells.map(c => addressCell(c, dense))) : null,
      m.blocks.length ? h('div', { class: 'addr-blocks' }, m.blocks.map(b => addressBlock(b, openBlock))) : null,
      detail,
      h('div', { class: 'columns' },
        freeRangeList(`Free in the pool: ${fmtCount(m.freePool)}${suffix}`, m.free.filter(r => r.pool)),
        freeRangeList(`Free for static addresses: ${fmtCount(m.freeStatic)}${suffix}`, m.free.filter(r => !r.pool))),
    ].filter(Boolean));
  }).catch(err => el.replaceChildren(errorNote(err)));
  return el;
}

const HA_ACTIONS = {
  maintenance: {
    label: 'Start maintenance',
    text: s => `${s.ha.partner} takes over all DHCP traffic and ${s.ha.name} stops serving. Afterwards ${s.ha.name} can be restarted or shut down safely.`,
  },
  'maintenance-cancel': { label: 'End maintenance', text: s => `${s.ha.name} and ${s.ha.partner} return to normal operation.` },
  sync: {
    label: 'Sync leases',
    text: s => `${s.ha.name} fetches all leases from ${s.ha.partner}. ${s.ha.partner} stops serving DHCP while this runs, for up to a minute.`,
  },
  reset: { label: 'Reset', text: s => `${s.ha.name} leaves the state ${s.ha.state}, goes back to waiting and synchronizes with ${s.ha.partner || 'its partner'}.` },
  continue: { label: 'Continue', text: s => `Resumes the HA state machine of ${s.ha.name} if it is paused.` },
};

// base is servers for kea-dhcp4 and dhcp6/servers for kea-dhcp6.
// The actions of a server card: its HA actions and its logging.
function serverActions(s, reload, base, family) {
  if (!meta.writable) return null;
  const path = action => `${base}/${encodeURIComponent(s.name)}/${action}`;
  const ha = (s.ha?.actions ?? []).map(a => h('button', {
    onclick: () => confirmDialog(HA_ACTIONS[a].label + ': ' + s.name, HA_ACTIONS[a].text(s), HA_ACTIONS[a].label,
      async () => showResult(await api('POST', path('ha/' + a)), reload)),
  }, HA_ACTIONS[a].label));
  const logging = s.reachable ? h('button', { onclick: () => openLogging(s.name, path('logging'), family, reload) }, 'Logging') : null;
  return ha.length || logging ? h('div', { class: 'card-actions' }, ha, logging) : null;
}

const HA_STATE_KIND = {
  'hot-standby': 'ok', 'load-balancing': 'ok', backup: 'ok', 'passive-backup': 'ok',
  terminated: 'crit', 'partner-down': 'warn', 'in-maintenance': 'warn', 'partner-in-maintenance': 'warn',
  waiting: 'warn', syncing: 'warn', ready: 'warn',
};

// haLink holds what belongs to the pair rather than to one server, as the primary sees it.
function haLink(ha, family) {
  const { local, remote } = ha['ha-servers'];
  const yes = (flag, bad) => flag === bad ? state('crit', flag ? 'yes' : 'no') : state('ok', flag ? 'yes' : 'no');
  return h('div', { class: 'panel pad ha-link' },
    h('h3', {}, 'HA connection ', h('span', { class: 'tag' }, ha['ha-mode']), familyTag(family)),
    h('dl', { class: 'facts' }, [
      ['Scopes', (local.scopes || []).join(', ') || '–'],
      remote && ['In touch', yes(remote['in-touch'], false)],
      remote && ['Communication interrupted', yes(remote['communication-interrupted'], true)],
      remote && ['Last contact', remote.age != null ? fmtDuration(remote.age) : '–'],
      remote && ['Clock skew', remote['clock-skew'] != null ? remote['clock-skew'] + ' s' : '–'],
      ['Unsent updates', fmtCount(ha.unsentUpdates)],
      remote && ['Unacked clients', fmtCount(remote['unacked-clients'])],
      ['System time (UTC)', local['system-time'] || '–'],
    ].filter(Boolean).map(([key, value]) => h('div', {}, h('dt', {}, key), h('dd', {}, value)))));
}

pages.audit = () => {
  const notice = h('div');
  const distinct = (rows, key) => [...new Set(rows.map(r => r[key]))].sort().map(v => ({ value: v, label: v }));
  const audit = dataTable({
    search: 'Search user, action or target',
    empty: 'No changes yet',
    pageSize: 50,
    filters: [
      { key: 'action', label: 'All actions', options: rows => distinct(rows, 'action'), match: (r, v) => r.action === v },
      { key: 'status', label: 'All results', options: rows => distinct(rows, 'status'), match: (r, v) => r.status === v },
      { key: 'user', label: 'All users', options: rows => distinct(rows, 'user'), match: (r, v) => r.user === v },
    ],
    columns: [
      { key: 'time', label: 'Time', class: 'mono', render: r => fmtTime(r.time) },
      { key: 'user', label: 'User', class: 'mono', search: r => r.user },
      { key: 'action', label: 'Action', class: 'mono', search: r => r.action },
      { key: 'target', label: 'Target', class: 'mono', search: r => r.target, render: r => [r.target, r.operationTarget ? [' ', h('span', { class: 'tag', title: `operation-target Kea was told to use: ${r.operationTarget}` }, r.operationTarget)] : null] },
      {
        key: 'status', label: 'Result',
        render: r => state({ ok: 'ok', failed: 'crit', partial: 'warn' }[r.status] || 'neutral',
          { ok: 'ok', failed: 'failed', partial: 'partial' }[r.status] || r.status),
      },
    ],
  });
  const backups = dataTable({
    search: 'Search backups',
    empty: 'No backups yet',
    pageSize: 25,
    columns: [
      { key: 'name', label: 'File', class: 'mono', search: r => r.name, render: r => h('a', { href: 'api/backups/' + encodeURIComponent(r.name), download: r.name }, r.name) },
      { key: 'size', label: 'Size', class: 'mono', render: r => fmtCount(r.size) + ' B' },
      { key: 'time', label: 'Time', class: 'mono', render: r => fmtTime(r.time) },
    ],
  });
  const load = async () => {
    try {
      const [entries, files] = await Promise.all([api('GET', 'audit'), api('GET', 'backups')]);
      audit.setRows(entries);
      backups.setRows(files);
    } catch (err) {
      notice.replaceChildren(errorNote(err));
    }
  };
  view.replaceChildren(h('div', { class: 'page-head' }, h('h1', {}, 'Audit log'), h('button', { onclick: load }, 'Refresh')),
    notice, audit.el, h('h2', {}, 'Configuration backups'), backups.el);
  load();
};

// The IPv4 page takes the rows and the HA connection from the dashboard; for
// IPv6 one answer brings all of it.
async function serverPageData(v6) {
  if (v6) {
    const d = await api('GET', 'dhcp6/servers');
    return { servers: d.servers, rows: d.rows, ha: d.ha, warnings: d.haWarnings, reachable: d.servers[0]?.reachable };
  }
  const [d, { servers }] = await Promise.all([api('GET', 'dashboard'), api('GET', 'servers')]);
  updateChip(d.server);
  return {
    servers, rows: d.servers, ha: d.ha, reachable: d.server.reachable,
    warnings: d.server.reachable ? d.haWarnings : d.warnings,
    single: { uptime: d.server.uptime, activeLeases: d.activeLeases },
  };
}

// The family of a card only shows when the columns stack on a narrow screen.
function familyTag(family) {
  return family ? h('span', { class: 'tag family-tag' }, family) : null;
}

function haCell(p, family) {
  if (p.ha.length) return haLink(p.ha[0], family);
  return p.reachable ? h('p', { class: 'muted' }, 'No HA: the hook libdhcp_ha is not loaded.') : h('div');
}

function serverCards(p, base, reload, family) {
  const several = p.servers.length > 1;
  return new Map(p.servers.map(s => [s.name, serverCard(s, p.rows.find(r => r.name === s.name) ?? p.single, several, reload, base, family)]));
}

// With kea-dhcp6, the page is a grid: one row for the HA connections and one per
// server, so that both families of a server stand at the same height.
pages.servers = () => {
  const body = h('div');
  const load = async () => {
    try {
      const [v4, v6] = await Promise.all([serverPageData(false), meta.dhcp6 ? serverPageData(true).catch(err => err) : null]);
      const v6ok = v6 && !(v6 instanceof Error);
      const cards4 = serverCards(v4, 'servers', load, v6 ? 'DHCPv4' : null);
      if (!v6) {
        body.replaceChildren(...[notes(v4.warnings), haCell(v4), h('div', { class: 'columns server-list' }, [...cards4.values()])].filter(Boolean));
        return;
      }
      const warnings = [...v4.warnings, ...(v6ok ? v6.warnings.map(w => ({ ...w, message: 'DHCPv6: ' + w.message })) : [])];
      const cards6 = v6ok ? serverCards(v6, 'dhcp6/servers', load, 'DHCPv6') : new Map();
      const names = [...new Set([...cards4.keys(), ...cards6.keys()])];
      body.replaceChildren(...[notes(warnings), h('div', { class: 'family-grid' },
        h('h2', {}, 'DHCPv4'), h('h2', {}, 'DHCPv6'),
        haCell(v4, 'DHCPv4'), v6ok ? haCell(v6, 'DHCPv6') : errorNote(v6),
        names.flatMap(name => [cards4.get(name) ?? h('div'), cards6.get(name) ?? h('div')]))].filter(Boolean));
    } catch (err) {
      body.replaceChildren(errorNote(err));
    }
  };
  view.replaceChildren(h('div', { class: 'page-head' }, h('h1', {}, 'Servers'), refreshControls(load)), body);
  load();
};
// HA used to have a page of its own
pages.ha = pages.servers;

function serverOverview(rows) {
  const table = dataTable({
    plain: true,
    columns: [
      {
        key: 'name', label: 'Server', class: 'mono',
        render: r => [h('a', { href: '#/servers' }, r.name), r.ipv6 ? h('span', { class: 'tag' }, 'IPv6') : null],
      },
      { key: 'role', label: 'Role' },
      { key: 'haState', label: 'State', render: r => r.reachable ? state(r.severity, r.haState || 'running') : state('crit', 'unreachable') },
      { key: 'version', label: 'Version', class: 'mono' },
      { key: 'uptime', label: 'Uptime', class: 'mono', render: r => r.uptime ? fmtDuration(r.uptime) : '–' },
      { key: 'activeLeases', label: 'Active leases', class: 'mono', render: r => r.activeLeases != null ? fmtCount(r.activeLeases) : '–' },
      {
        key: 'differences', label: 'Configuration',
        render: r => r.role === 'primary' ? state('ok', 'source')
          : r.differences == null ? state('neutral', 'unknown')
            : r.differences ? state('warn', `${r.differences} differ`) : state('ok', 'in sync'),
      },
    ],
  });
  table.setRows(rows);
  return table.el;
}

function serverState(s) {
  if (!s.reachable) return state('crit', 'unreachable');
  if (s.role === 'primary') return state('ok', 'source');
  return s.differences.length ? state('warn', s.differences.length === 1 ? '1 difference' : `${s.differences.length} differences`) : state('ok', 'in sync');
}

// serverCard joins the comparison of a server with its row of the dashboard.
function serverCard(s, row, several, reload, base, family) {
  const syncable = s.differences.filter(d => !d.manual);
  const removed = syncable.filter(d => d.change === 'extra').length;
  const changeText = { missing: 'missing here', extra: 'only here', different: 'different' };
  return h('div', { class: 'panel pad server-card' },
    h('h3', {}, s.name, familyTag(family)),
    kvRows([
      ['State', s.reachable ? state('ok', 'reachable') : state('crit', 'unreachable')],
      several && ['Role', s.role],
      ['Version', s.version || '–'],
      row?.uptime && ['Uptime', fmtDuration(row.uptime)],
      row?.activeLeases != null && ['Active leases', fmtCount(row.activeLeases)],
      s.ha && ['HA role', s.ha.name.toLowerCase() === s.name.toLowerCase() ? s.ha.role : `${s.ha.role} (${s.ha.name})`],
      s.ha && ['HA state', state(HA_STATE_KIND[s.ha.state] || 'neutral', s.ha.state)],
      several && ['Configuration', serverState(s)],
    ]),
    s.error ? h('div', { class: 'note crit' }, s.error) : null,
    serverActions(s, reload, base, family),
    s.differences.length ? h('ul', { class: 'steps' }, s.differences.map(d => h('li', {},
      state(d.change === 'extra' ? 'crit' : 'warn', changeText[d.change]),
      h('span', { class: 'detail' }, `${d.kind} ${d.target}${d.manual ? ' (fix in the configuration file)' : ''}`)))) : null,
    meta.writable && syncable.length ? h('button', {
      class: 'primary',
      onclick: () => confirmDialog('Copy from primary',
        `Make ${s.name} match the primary? ${syncable.length} entries change${removed ? `, ${removed} of them are deleted on ${s.name}` : ''}.`, 'Copy',
        async () => showResult(await api('POST', `${base}/${encodeURIComponent(s.name)}/sync`), reload)),
    }, 'Copy from primary') : null);
}

const LOG_SEVERITIES = ['FATAL', 'ERROR', 'WARN', 'INFO', 'DEBUG'];

async function openLogging(name, path, family, reload) {
  try {
    const g = await api('GET', path);
    loggingDialog({ ...g, running: g.loggers, name, family, save: false }, path, reload);
  } catch (err) {
    showDialog(h('h2', {}, 'Logging of ' + name), errorNote(err),
      h('div', { class: 'dialog-actions' }, h('button', { onclick: closeDialog }, 'Close')));
  }
}

// sameLoggers compares names, severities and debug levels, in any order.
function sameLoggers(a, b) {
  const keys = list => list.map(l => `${l.name} ${l.severity} ${l.severity === 'DEBUG' ? l.debugLevel : 0}`).sort().join('\n');
  return keys(a) === keys(b);
}

// One logger: its name, severity and debug level. Where it writes is only shown.
function loggerRow(list, l, names) {
  const name = h('input', { class: 'mono-input', required: true, placeholder: 'kea-dhcp4.packets', 'aria-label': 'Logger name', value: l.name || '', list: names });
  const severity = h('select', { 'aria-label': 'Severity' }, LOG_SEVERITIES.map(v => h('option', { value: v }, v)));
  severity.value = l.severity || 'INFO';
  const level = h('input', { type: 'number', min: 0, max: 99, class: 'mono-input', 'aria-label': 'Debug level', title: 'Debug level, 0 to 99: the higher, the more detail', value: String(l.debugLevel ?? 0) });
  const debugOnly = () => { level.disabled = severity.value !== 'DEBUG'; };
  severity.addEventListener('change', debugOnly);
  debugOnly();
  const output = h('span', { class: 'muted mono logger-output', title: 'Output' }, l.output || (l.name ? 'default' : 'as the main logger'));
  const row = h('div', { class: 'logger-row' }, name, severity, level, output, h('button', { type: 'button', class: 'small', 'aria-label': 'Remove logger', onclick: () => row.remove() }, '×'));
  rowReaders.set(row, () => ({ name: name.value.trim(), severity: severity.value, debugLevel: Number(level.value) || 0, output: l.output }));
  list.append(row);
}

// The loggers of one server. Kea has no command for them, so a change reloads the
// server with config-set; it goes to the configuration file only when asked for.
function loggingDialog(g, path, reload) {
  const names = 'logger-names';
  const list = h('div', {});
  g.loggers.forEach(l => loggerRow(list, l, names));
  const save = h('input', { type: 'checkbox', checked: g.save });
  const blocked = g.blockers.length > 0;
  const title = ['Logging of ', g.name, familyTag(g.family)];
  showDialog(h('form', {
    onsubmit: event => {
      event.preventDefault();
      const body = { loggers: readRows(list), save: save.checked };
      // Kea already logs like this since a change that was not saved
      if (body.save && sameLoggers(g.running, body.loggers)) {
        confirmDialog('Save logging of ' + g.name, 'Kea already logs like this. Write it to the configuration file, without a reload?', 'Save',
          async () => showResult(await api('PUT', path, body), reload));
        return;
      }
      confirmReload({
        title: `Reload ${g.name}?`,
        warning: `Kea has no command for its logging, so Kea Roost sends the whole configuration of ${g.name} with config-set. The server reloads completely and answers no DHCP request for a few seconds; an HA partner covers for it. Leases and reservations stay.`,
        details: [...(body.save ? [] : ['Not saved to the configuration file: after a restart, Kea logs as before. The next change that Kea Roost saves writes these log levels to the file as well.']), ...g.notes],
        back: () => loggingDialog({ ...g, loggers: body.loggers, save: body.save }, path, reload),
        label: 'Reload', busy: 'Reloading the server…', wait: 'Kea Roost waits for HA to settle after the reload.',
        path, body, reload,
      });
    },
  },
    h('h2', {}, title),
    h('p', { class: 'muted' }, 'Severity from FATAL to DEBUG; with DEBUG, the debug level from 0 to 99 adds detail. A logger below the main one, such as .packets or .leases, only logs its part. A new logger writes where the main logger writes.'),
    blocked ? h('div', { class: 'notes' }, g.blockers.map(b => h('div', { class: 'note warn' }, b))) : null,
    h('datalist', { id: names }, g.suggestions.map(n => h('option', { value: n }))),
    list,
    g.loggers.length ? null : h('p', { class: 'muted' }, 'No loggers: Kea logs at INFO to its standard output.'),
    h('div', {}, h('button', { type: 'button', class: 'small', onclick: () => loggerRow(list, { name: '', severity: 'DEBUG' }, names) }, 'Add logger')),
    h('label', { class: 'check' }, save, 'Save to the configuration file; otherwise it lasts until Kea restarts'),
    h('div', { class: 'dialog-actions' }, h('button', { type: 'button', onclick: closeDialog }, 'Cancel'),
      h('button', { class: 'primary', type: 'submit', disabled: blocked }, 'Save'))));
  dialog.classList.add('wide');
}

const SEVERITY_KIND = { info: 'neutral', ok: 'ok', warn: 'warn', crit: 'crit' };

function kvRows(rows) {
  return h('dl', { class: 'kv' }, rows.filter(Boolean).flatMap(([key, value]) => [h('dt', {}, key), h('dd', {}, value)]));
}

function clientCard(title, rows, empty, action) {
  return h('div', { class: 'client-card' }, h('h3', {}, title), rows ? kvRows(rows) : h('p', { class: 'muted' }, empty), action);
}

// Offers a reservation for what the popup knows about a client without one.
function reserveClient(c) {
  if (c.reservation || !meta.writable || !(c.hwAddress || c.lease?.clientId)) return null;
  const source = c.lease || { ipAddress: c.ipAddress, hwAddress: c.hwAddress, clientId: '', hostname: c.name || '' };
  const reopen = () => clientDialog(c.hwAddress || c.ipAddress);
  return h('button', {
    class: 'small card-action',
    onclick: () => reserveLease(source, reopen).catch(err => dialog.append(errorNote(err))),
  }, 'Reserve');
}

function closeButton() {
  return h('button', { class: 'dialog-close', title: 'Close', 'aria-label': 'Close', onclick: closeDialog }, '×');
}

function explainSteps(steps) {
  return h('ol', { class: 'explain' }, steps.map(s => h('li', { class: SEVERITY_KIND[s.severity] },
    h('span', { class: 'step-title' }, s.title), h('span', { class: 'step-detail' }, s.detail))));
}

function optionTable(options) {
  if (!options.length) return h('p', { class: 'muted' }, 'No options');
  return h('div', { class: 'table-wrap' }, h('table', {},
    h('thead', {}, h('tr', {}, h('th', {}, 'Option'), h('th', {}, 'Value'), h('th', {}, 'From'))),
    h('tbody', {}, options.map(o => h('tr', {},
      h('td', { class: 'mono' }, o.name),
      h('td', { class: 'mono wrap' }, o.data, o.overrides.map(x => h('div', { class: 'overridden', title: 'Overridden' }, `${x.data} (${x.source})`))),
      h('td', {}, h('span', { class: 'tag' }, o.source)))))));
}

function clientActions(c) {
  const actions = [];
  if (c.reservation) actions.push(h('a', { class: 'button', href: searchLink('reservations', c.reservation.identifier) }, 'Open reservation'));
  if (c.lease) actions.push(h('a', { class: 'button', href: searchLink('leases', c.lease.ipAddress) }, 'Open lease'));
  if (meta.devices && c.device) actions.push(h('a', { class: 'button', href: searchLink('devices', c.hwAddress) }, 'Open device'));
  return actions.length ? h('div', { class: 'dialog-actions' }, actions) : null;
}

function clientBody(c) {
  const l = c.lease;
  const r = c.reservation;
  const d = c.device;
  const w = c.wifi;
  return [
    closeButton(),
    h('h2', {}, c.name || c.hwAddress || c.ipAddress),
    h('p', { class: 'client-sub' }, [c.hwAddress, c.ipAddress, c.vendor].filter(Boolean).join(' · ')),
    notes(c.warnings.map(message => ({ severity: 'warn', message }))),
    h('div', { class: 'client-grid' },
      clientCard('Lease', l && [
        ['Address', l.ipAddress],
        ['State', state(leaseStateKind[l.state] || 'warn', l.state)],
        ['Contact', fmtShort(l.started)],
        ['Remaining', fmtDuration(l.remaining)],
      ], 'No lease'),
      clientCard('Reservation', r && [
        ['Address', r.ipAddress || '–'],
        ['Hostname', r.hostname || '–'],
        ['Scope', r.subnetId ? `subnet ${r.subnetId}` : 'global'],
        r.classes.length ? ['Classes', classTags(r.classes)] : null,
        bootTexts(r.boot).length ? ['Network boot', bootTexts(r.boot).map(text => h('div', { class: 'mono' }, text))] : null,
        r.comment ? ['Comment', r.comment] : null,
      ], 'No reservation', reserveClient(c)),
      clientCard('Network', d && [
        ['Last seen', fmtAge(d.lastSeen)],
        d.firstSeen ? ['First seen', fmtShort(d.firstSeen)] : null,
        ['Addresses', d.addresses.length ? d.addresses.map(ip => h('div', {}, ip)) : '–'],
        d.ipv6.length ? ['IPv6', d.ipv6.map(ip => h('div', { class: 'mono' }, ip))] : null,
        d.hostname ? ['DNS name', d.hostname] : null,
      ], 'Not seen'),
      w ? clientCard('WiFi', [['Access point', w.accessPoint], ['Network', w.interface], ['Signal', `${w.signal} dBm`], ['Connected', fmtDuration(w.connectedTime)]]) : null),
    h('h3', {}, c.explanation.static ? 'Why it has this address' : 'Why it gets this address'),
    explainSteps(c.explanation.steps),
    c.explanation.unknown.length ? h('div', { class: 'notes' }, h('div', { class: 'note' },
      h('strong', {}, 'Depends on what the client sends: '), c.explanation.unknown.join(' '))) : null,
    h('h3', {}, c.explanation.static ? 'Options it would get over DHCP' : 'Options it receives'),
    optionTable(c.explanation.options),
    c.history.length ? h('h3', {}, 'Changes') : null,
    c.history.length ? h('ul', { class: 'history' }, c.history.map(a => h('li', {},
      h('span', { class: 'mono' }, fmtShort(a.time)), ' ',
      state({ ok: 'ok', failed: 'crit', partial: 'warn' }[a.status] || 'neutral', a.action), ' ',
      h('span', { class: 'muted' }, a.user)))) : null,
    clientActions(c),
  ];
}

// client6Link opens the IPv6 popup of an address.
function client6Link(address, label) {
  return h('a', { href: '#', class: 'client-link', title: 'Show details', onclick: event => { event.preventDefault(); client6Dialog(address); } }, label ?? address);
}

async function client6Dialog(address) {
  showDialog(closeButton(), h('h2', {}, address), h('p', { class: 'muted' }, 'Loading…'));
  dialog.classList.add('wide');
  const opened = dialogGeneration;
  const current = () => opened === dialogGeneration && dialog.open;
  try {
    const c = await api('GET', 'dhcp6/clients/' + encodeURIComponent(address));
    if (!current()) return;
    showDialog(...client6Body(c).filter(Boolean));
    dialogGeneration = opened;
    dialog.classList.add('wide');
  } catch (err) {
    if (current()) showDialog(closeButton(), h('h2', {}, address), errorNote(err));
  }
}

function client6Body(c) {
  const l = c.lease;
  const r = c.reservation;
  const device = l?.device || r?.device;
  return [
    closeButton(),
    h('h2', {}, c.name || c.address),
    h('p', { class: 'client-sub' }, [c.address, l?.duid || (r?.identifierType === 'duid' ? r.identifier : ''), l?.hwAddress || r?.hwAddress].filter(Boolean).join(' · ')),
    notes(c.warnings.map(message => ({ severity: 'warn', message }))),
    h('div', { class: 'client-grid' },
      clientCard('Lease', l && [
        ['Address', l.prefix ? `${l.address}/${l.prefixLen}` : l.address],
        ['State', state(leaseStateKind[l.state] || 'warn', l.state)],
        ['Contact', fmtShort(l.started)],
        ['Remaining', fmtDuration(l.remaining)],
      ], 'No lease'),
      clientCard('Reservation', r && [
        ['Addresses', r.addresses.length ? r.addresses.join(', ') : '–'],
        r.prefixes.length ? ['Prefixes', r.prefixes.join(', ')] : null,
        ['Hostname', r.hostname || '–'],
        ['By', `${r.identifierType} ${r.identifier}`],
        r.comment ? ['Comment', r.comment] : null,
      ], 'No reservation'),
      clientCard('Network', c.device && [
        ['Last seen', fmtAge(c.device.lastSeen)],
        c.device.firstSeen ? ['First seen', fmtShort(c.device.firstSeen)] : null,
        c.device.ipv6.length ? ['IPv6', c.device.ipv6.map(ip => h('div', { class: 'mono' }, ip))] : null,
        c.device.addresses.length ? ['IPv4', c.device.addresses.map(ip => h('div', {}, ip))] : null,
      ], 'Not seen'),
      l?.wifi ? clientCard('WiFi', [['Access point', l.wifi.accessPoint], ['Network', l.wifi.interface], ['Signal', `${l.wifi.signal} dBm`], ['Connected', fmtDuration(l.wifi.connectedTime)]]) : null,
      clientCard('IPv4 device', device && [
        ['Name', device.hostname || '–'],
        ['Address', clientLink(device.ipAddress)],
      ], 'Unknown')),
    h('h3', {}, 'Why it has this address'),
    explainSteps(c.explanation.steps),
    c.explanation.unknown.length ? h('div', { class: 'notes' }, h('div', { class: 'note' }, c.explanation.unknown.join(' '))) : null,
    h('h3', {}, 'Options it receives'),
    optionTable(c.explanation.options),
    c.history.length ? h('h3', {}, 'Changes') : null,
    c.history.length ? h('ul', { class: 'history' }, c.history.map(a => h('li', {},
      h('span', { class: 'mono' }, fmtShort(a.time)), ' ',
      state({ ok: 'ok', failed: 'crit', partial: 'warn' }[a.status] || 'neutral', a.action), ' ',
      h('span', { class: 'muted' }, a.user)))) : null,
  ];
}

async function clientDialog(id) {
  showDialog(closeButton(), h('h2', {}, id), h('p', { class: 'muted' }, 'Loading…'));
  dialog.classList.add('wide');
  const opened = dialogGeneration;
  // closing it, or opening something else, while it loads wins over a late answer
  const current = () => opened === dialogGeneration && dialog.open;
  try {
    const c = await api('GET', 'clients/' + encodeURIComponent(id));
    if (!current()) return;
    showDialog(...clientBody(c).filter(Boolean));
    dialogGeneration = opened;
    dialog.classList.add('wide');
  } catch (err) {
    if (current()) showDialog(closeButton(), h('h2', {}, id), errorNote(err));
  }
}

function funnelRow(label, value, peak) {
  const fill = h('div', {});
  fill.style.width = (peak ? value / peak * 100 : 0) + '%';
  return h('div', { class: 'funnel-row' }, h('span', { class: 'name' }, label), h('div', { class: 'meter' }, fill), h('span', { class: 'num' }, fmtCount(value)));
}

function trafficCard(t) {
  const peak = Math.max(t.discover, t.offer, t.request, t.ack, 1);
  const trouble = [['NAK', t.nak], ['Declined', t.decline], ['Dropped', t.dropped], ['Malformed', t.parseFailed], ['No address', t.allocFailed], ['Conflicts', t.conflicts]];
  return h('div', { class: 'panel pad' },
    h('h3', {}, t.server, t.standby ? h('span', { class: 'tag', title: 'A standby leaves requests to the primary' }, 'standby') : null),
    h('p', { class: 'muted' }, `Since Kea started ${fmtDuration(t.uptime)} ago: ${fmtCount(t.received)} received, ${fmtCount(t.sent)} sent`),
    funnelRow('Discover', t.discover, peak), funnelRow('Offer', t.offer, peak), funnelRow('Request', t.request, peak), funnelRow('Ack', t.ack, peak),
    h('div', { class: 'counters' }, trouble.map(([name, value]) => h('div', { class: value ? 'counter warn' : 'counter' }, h('b', {}, fmtCount(value)), h('span', {}, name)))));
}

function checkPanel(title, checks) {
  return h('div', { class: 'panel pad' }, h('h3', {}, title),
    h('ul', { class: 'checks' }, checks.map(c => h('li', {}, state(SEVERITY_KIND[c.severity], c.name), h('span', { class: 'detail' }, c.detail)))));
}

// Leads from a finding to its entry.
function findingLink(f) {
  if (f.page === 'client') return clientLink(f.query, f.target);
  if (!f.page) return f.target;
  if (f.ipv6) return h('a', { href: `#/${f.page}?v=6${f.query ? '&q=' + encodeURIComponent(f.query) : ''}` }, f.target);
  return h('a', { href: f.query ? searchLink(f.page, f.query) : '#/' + f.page }, f.target);
}

// The number on top opens the list behind it, problems first.
function checkSummary(checks, open, expanded) {
  const rank = { crit: 0, warn: 1, info: 2, ok: 3 };
  const sorted = checks.toSorted((a, b) => rank[a.severity] - rank[b.severity]);
  const passed = checks.filter(c => c.severity === 'ok').length;
  const text = open ? `${open} open points, ${passed} checks passed` : `${passed} checks passed`;
  const details = h('details', { class: 'check-list' },
    h('summary', { title: sorted.map(c => `${checkLabel(c)}: ${c.detail}`).join('\n') }, text),
    h('ul', { class: 'checks' }, sorted.map(c => h('li', {}, state(SEVERITY_KIND[c.severity], checkLabel(c)), h('span', { class: 'detail' }, c.detail)))));
  details.open = expanded;
  return details;
}

// Shows what the review looks at, also while it finds nothing.
function ruleSummary(rules, expanded, remember) {
  const run = rules.filter(r => !r.skipped);
  const hits = run.filter(r => r.findings).length;
  const hiddenCount = run.reduce((sum, r) => sum + (r.hidden || 0), 0);
  const result = r => r.skipped ? state('neutral', r.skipped)
    : r.findings ? state('warn', r.findings === 1 ? '1 finding' : `${r.findings} findings`)
      : r.hidden ? state('neutral', `${r.hidden} hidden`) : state('ok', 'nothing found');
  const details = h('details', { class: 'check-list rule-list' },
    h('summary', {}, `${run.length} rules checked, ${hits} with findings${hiddenCount ? `, ${hiddenCount} hidden` : ''}`),
    h('ul', { class: 'checks' }, rules.map(r => h('li', {}, result(r), h('span', { class: 'detail' }, r.title)))));
  details.open = expanded;
  details.addEventListener('toggle', () => remember(details.open));
  return details;
}

pages.health = () => {
  const body = h('div', {});
  let listOpen = false;
  let rulesOpen = false;
  const findings = dataTable({
    search: 'Search findings',
    empty: 'Nothing to report',
    filters: [{
      key: 'hidden', label: 'All findings', default: 'shown',
      options: () => [{ value: 'shown', label: 'Open findings' }, { value: 'hidden', label: 'Hidden findings' }],
      match: (r, v) => (r.hidden ? 'hidden' : 'shown') === v,
    }],
    actions: meta.writable ? [r => h('button', {
      class: 'small',
      title: r.hidden ? 'Show this finding again' : 'This is intended: stop reporting it',
      onclick: () => hideFinding(r, !r.hidden),
    }, r.hidden ? 'Show' : 'Hide')] : [],
    columns: [
      {
        key: 'severity', label: 'Level', sort: r => ['crit', 'warn', 'info'].indexOf(r.severity),
        render: r => state(SEVERITY_KIND[r.severity], severityWord(r.severity)),
      },
      { key: 'area', label: 'Area', search: r => r.ipv6 ? `${r.area} IPv6` : r.area, render: r => r.ipv6 ? [r.area, ' ', h('span', { class: 'tag' }, 'IPv6')] : r.area },
      { key: 'target', label: 'Entry', class: 'mono', search: r => r.target, render: findingLink },
      { key: 'message', label: 'Finding', class: 'wrap', search: r => r.message },
    ],
    initialSort: 'severity',
  });
  const hideFinding = async (f, hidden) => {
    try {
      await api('POST', 'findings/hide', { rule: f.rule, target: f.target, hidden });
      load();
    } catch (err) {
      body.prepend(errorNote(err));
    }
  };
  const load = async () => {
    try {
      const r = await api('GET', 'health');
      const groups = new Map();
      for (const c of r.checks) groups.set(c.server || 'General', [...(groups.get(c.server || 'General') || []), c]);
      const count = list => list.filter(x => x.severity === 'warn' || x.severity === 'crit').length;
      const open = count(r.checks) + count(r.findings.filter(f => !f.hidden));
      findings.setRows(r.findings);
      const details = checkSummary(r.checks, open, listOpen);
      details.addEventListener('toggle', () => { listOpen = details.open; });
      body.replaceChildren(
        h('div', { class: 'health-summary ' + SEVERITY_KIND[r.severity] },
          state(SEVERITY_KIND[r.severity], r.severity === 'ok' ? 'All good' : r.severity === 'crit' ? 'Needs attention' : 'Worth a look'),
          details),
        h('div', { class: 'columns' }, [...groups].map(([name, checks]) => checkPanel(name, checks))),
        h('h2', {}, 'DHCP traffic'),
        r.traffic.length ? h('div', { class: 'columns' }, r.traffic.map(trafficCard)) : h('div', { class: 'panel empty' }, 'No statistics'),
        h('h2', {}, 'Configuration review'),
        ruleSummary(r.rules, rulesOpen, value => { rulesOpen = value; }),
        findings.el);
    } catch (err) {
      body.replaceChildren(errorNote(err));
    }
  };
  view.replaceChildren(h('div', { class: 'page-head' }, h('h1', {}, 'Health'), refreshControls(load)), body);
  load();
};

pages.settings = () => {
  const notice = h('div');
  const groups = h('div', {});
  const form = h('form', {
    onsubmit: async event => {
      event.preventDefault();
      const values = {};
      for (const input of form.querySelectorAll('input')) values[input.name] = Number(input.value);
      try {
        draw(await api('PUT', 'settings', values));
        notice.replaceChildren(h('div', { class: 'note ok' }, 'Settings saved.'));
      } catch (err) {
        notice.replaceChildren(errorNote(err));
      }
    },
  }, groups, h('div', { class: 'dialog-actions' }, h('button', { class: 'primary', type: 'submit' }, 'Save')));
  const draw = fields => {
    const names = [...new Set(fields.map(f => f.group))];
    groups.replaceChildren(...names.map(name => h('div', { class: 'panel pad setting-group' }, h('h3', {}, name),
      fields.filter(f => f.group === name).map(f => h('label', { class: 'setting' },
        h('span', { class: 'setting-name' }, f.label, f.changed ? h('span', { class: 'tag', title: `Default: ${f.default}` }, 'changed') : null),
        h('span', { class: 'setting-value' },
          h('input', { class: 'mono-input', type: 'number', name: f.key, min: String(f.min), max: String(f.max), value: f.value, required: true }), ' ', f.unit),
        h('span', { class: 'muted setting-help' }, `${f.help} Default: ${f.default}.`))))));
  };
  view.replaceChildren(h('div', { class: 'page-head' }, h('h1', {}, 'Settings')), notice, form, ...(meta.writable ? [usersSection(), tokensSection()] : []));
  api('GET', 'settings').then(draw).catch(err => notice.replaceChildren(errorNote(err)));
};

function updateChip(server) {
  document.getElementById('server-chip').replaceChildren(
    server.reachable ? state('ok', server.name) : state('crit', server.name + ' offline'));
}

async function route() {
  stopRefresh();
  if (dialog.open) closeDialog();
  const [name, query] = location.hash.replace('#/', '').split('?');
  // own properties only: a link to #/constructor must not reach what objects inherit
  const page = Object.hasOwn(pages, name) ? name : 'dashboard';
  for (const a of document.querySelectorAll('nav a')) a.classList.toggle('active', a.getAttribute('data-page') === page);
  await loadClassOptions();
  pages[page](new URLSearchParams(query));
}

function themeControls() {
  const bind = (id, key, value) => {
    const select = /** @type {HTMLSelectElement} */ (document.getElementById(id));
    select.value = value;
    select.addEventListener('change', () => {
      localStorage.setItem(key, select.value);
      window.applyTheme();
    });
  };
  bind('theme-select', 'theme', document.documentElement.dataset.theme);
  bind('mode-select', 'mode', localStorage.getItem('mode') || 'auto');
}

function authBox(title, intro, form, error) {
  /** @type {HTMLElement} */ (document.querySelector('header.top nav')).hidden = true;
  view.replaceChildren(h('div', { class: 'auth-box panel pad' },
    h('h1', {}, title), intro ? h('p', { class: 'muted' }, intro) : null, error, form));
  form.querySelector('input')?.focus();
}

function authField(label, input) {
  return h('label', { class: 'auth-field' }, h('span', {}, label), input);
}

// Why a single sign-on came back without a login. The provider's own text is not
// shown, so that it cannot put anything into the page.
const SSO_ERRORS = {
  denied: 'The login was cancelled or refused at the provider.',
  expired: 'The login took too long or was started in another browser. Try again.',
  unreachable: 'The single sign-on provider cannot be reached. The log of Kea Roost tells more.',
  failed: 'The single sign-on failed. The log of Kea Roost tells why.',
  unknown: 'There is no Kea Roost account for this login. An admin can create one of the same name, or let groups decide the role.',
  nogroup: 'This login is in none of the groups that may use Kea Roost.',
  taken: 'This login or this account is linked already. An admin can remove the link under Users.',
  lastadmin: 'The provider no longer gives this account the admin role, but it is the last admin. Give it the admin group at the provider, or make another admin first.',
};

// ssoButton starts the login at the provider; a full page load, since the browser
// leaves for the provider and comes back.
function ssoButton(session, primary) {
  if (!session?.sso) return null;
  return h('button', { type: 'button', class: primary ? 'primary' : '', onclick: () => { location.href = 'api/login/oidc'; } },
    `Log in with ${session.sso.label}`);
}

// ssoNotice shows the reason the provider sent the browser back with, once.
function ssoNotice() {
  const params = new URLSearchParams(location.search);
  const reason = params.get('sso');
  if (!reason) return null;
  history.replaceState(null, '', location.pathname + location.hash);
  // the reason comes from the address: only own keys count, not what objects inherit
  return h('div', { class: 'notes' }, h('div', { class: 'note crit' }, Object.hasOwn(SSO_ERRORS, reason) ? SSO_ERRORS[reason] : SSO_ERRORS.failed));
}

function loginView(session) {
  const error = h('div');
  const notice = ssoNotice();
  if (notice) error.append(notice);
  const sso = ssoButton(session, !session?.passwordLogin);
  if (session && !session.passwordLogin) {
    authBox('Log in', '', h('form', { onsubmit: event => event.preventDefault() }, sso), error);
    return;
  }
  const name = h('input', { name: 'username', autocomplete: 'username', required: true });
  const password = h('input', { name: 'password', type: 'password', autocomplete: 'current-password', required: true });
  const submit = async event => {
    event.preventDefault();
    try {
      const r = await api('POST', 'login', { name: name.value, password: password.value });
      if (r.totp) codeView(r.ticket);
      else location.reload();
    } catch (err) {
      error.replaceChildren(errorNote(err));
      password.value = '';
      password.focus();
    }
  };
  authBox('Log in', '', h('form', { onsubmit: submit }, authField('User name', name), authField('Password', password),
    h('button', { class: 'primary', type: 'submit' }, 'Log in'),
    sso ? h('p', { class: 'muted auth-or' }, 'or') : null, sso), error);
}

function codeView(ticket) {
  const error = h('div');
  const code = h('input', { name: 'code', inputmode: 'numeric', autocomplete: 'one-time-code', pattern: '[0-9 ]{6,7}', required: true });
  const submit = async event => {
    event.preventDefault();
    try {
      await api('POST', 'login/totp', { ticket, code: code.value });
      location.reload();
    } catch (err) {
      error.replaceChildren(errorNote(err));
      code.value = '';
      code.focus();
    }
  };
  authBox('2FA', 'Enter the TOTP code.', h('form', { onsubmit: submit },
    authField('Code', code), h('div', { class: 'dialog-actions' },
      h('button', { type: 'button', onclick: () => location.reload() }, 'Back'), h('button', { class: 'primary', type: 'submit' }, 'Log in'))), error);
}

function setupView(session) {
  const error = h('div');
  const notice = ssoNotice();
  if (notice) error.append(notice);
  const sso = ssoButton(session, false);
  const code = h('input', { name: 'code', autocomplete: 'off', required: true });
  const name = h('input', { name: 'username', autocomplete: 'username', required: true, value: 'admin' });
  const password = h('input', { name: 'password', type: 'password', autocomplete: 'new-password', minlength: '12', required: true });
  const repeat = h('input', { type: 'password', autocomplete: 'new-password', minlength: '12', required: true });
  const submit = async event => {
    event.preventDefault();
    if (password.value !== repeat.value) {
      error.replaceChildren(h('div', { class: 'note crit' }, 'The passwords differ.'));
      return;
    }
    try {
      await api('POST', 'setup', { code: code.value, name: name.value, password: password.value });
      location.reload();
    } catch (err) {
      error.replaceChildren(errorNote(err));
    }
  };
  authBox('Welcome to Kea Roost',
    'There is no account yet. Create the first admin with the setup code Kea Roost printed to its log, for example with "docker compose logs kea-roost".',
    h('form', { onsubmit: submit }, authField('Setup code', code), authField('User name', name),
      authField('Password, at least 12 characters', password), authField('Password again', repeat),
      h('button', { class: 'primary', type: 'submit' }, 'Create admin'),
      sso ? h('p', { class: 'muted auth-or' }, 'or, if the groups of the provider give the admin role') : null, sso), error);
}

// linkForm ties the account to the login at the provider. Like a new password it
// asks for the password and the code, so that an open session alone cannot do it.
function linkForm(a, error) {
  const password = h('input', { type: 'password', autocomplete: 'current-password', required: true });
  const code = a.totp ? h('input', { inputmode: 'numeric', autocomplete: 'one-time-code', required: true }) : null;
  return h('form', {
    onsubmit: async event => {
      event.preventDefault();
      try {
        const { ticket } = await api('POST', 'account/sso-link', { password: password.value, code: code?.value ?? '' });
        location.href = 'api/login/oidc?link=' + encodeURIComponent(ticket);
      } catch (err) {
        error.replaceChildren(errorNote(err));
      }
    },
  }, h('p', { class: 'muted' }, `Link this account with your login at ${ssoInfo.label}, then log in there.`),
  authField('Current password', password), code ? authField('TOTP code', code) : null,
  h('button', { type: 'submit' }, `Link with ${ssoInfo.label}`));
}

function accountDialog(notice) {
  const error = h('div');
  if (notice instanceof Node) error.append(h('div', { class: 'notes' }, notice));
  // linking is the safe way to move an account to single sign-on: the user proves
  // the account here first, with password and 2FA
  const sso = h('div');
  const body = h('div');
  const current = h('input', { type: 'password', autocomplete: 'current-password', required: true });
  const next = h('input', { type: 'password', autocomplete: 'new-password', minlength: '12', required: true });
  const changePassword = h('form', {
    onsubmit: async event => {
      event.preventDefault();
      try {
        await api('PUT', 'account/password', { current: current.value, new: next.value });
        current.value = next.value = '';
        error.replaceChildren(h('div', { class: 'note ok' }, 'Password changed. Other sessions of your account ended.'));
      } catch (err) {
        error.replaceChildren(errorNote(err));
      }
    },
  }, h('h3', {}, 'Password'), authField('Current password', current), authField('New password, at least 12 characters', next),
  h('button', { type: 'submit' }, 'Change password'));
  // the switch shows the state; flipping it opens the step that changes it, and the
  // change itself is confirmed with the current password and a code of the app
  const drawTOTP = async () => {
    const a = await api('GET', 'account');
    const toggle = h('input', { type: 'checkbox', role: 'switch', class: 'switch', checked: a.totp });
    const head = [h('h3', {}, '2FA'), h('label', { class: 'check' }, toggle, ' TOTP')];
    const confirmForm = (intro, button, buttonClass, send) => {
      const code = h('input', { inputmode: 'numeric', autocomplete: 'one-time-code', required: true });
      const password = h('input', { type: 'password', autocomplete: 'current-password', required: true });
      return h('form', {
        onsubmit: async event => {
          event.preventDefault();
          try {
            await send(code.value, password.value);
            error.replaceChildren();
            drawTOTP();
          } catch (err) {
            error.replaceChildren(errorNote(err));
          }
        },
      }, ...intro, authField('TOTP code', code), authField('Current password', password),
      h('div', { class: 'dialog-actions' }, h('button', {
        type: 'button',
        onclick: () => {
          error.replaceChildren();
          drawTOTP();
        },
      }, 'Cancel'), h('button', { class: buttonClass, type: 'submit' }, button)));
    };
    toggle.onchange = async () => {
      if (a.totp) {
        body.replaceChildren(...head, confirmForm([], 'Turn off', 'danger',
          (code, password) => api('DELETE', 'account/totp', { code, password })));
        return;
      }
      let setup;
      try {
        setup = await api('POST', 'account/totp');
      } catch (err) {
        error.replaceChildren(errorNote(err));
        toggle.checked = false;
        return;
      }
      const qr = h('img', { class: 'totp-qr', alt: 'TOTP QR code', src: `api/account/totp/qr?${Date.now()}` });
      body.replaceChildren(...head, confirmForm([
        h('p', {}, 'Scan the QR code or enter the secret in your TOTP app.'),
        qr, h('p', { class: 'mono totp-secret' }, setup.secret.match(/.{1,4}/g).join(' ')),
      ], 'Turn on', 'primary', (code, password) => api('POST', 'account/totp/confirm', { code, password })));
    };
    body.replaceChildren(...head);
  };
  // an account of single sign-on only has no password to change or to confirm 2FA with
  const ssoOnly = h('p', { class: 'muted', hidden: true }, 'This account logs in with single sign-on only; its password and second factor are managed by the provider.');
  api('GET', 'account').then(a => {
    if (ssoInfo) {
      sso.replaceChildren(h('h3', {}, 'Single sign-on'), a.sso
        ? h('p', { class: 'muted' }, `Linked with ${ssoInfo.label}.`)
        : linkForm(a, error));
    }
    if (a.password) return;
    changePassword.hidden = body.hidden = true;
    ssoOnly.hidden = false;
  }).catch(() => {});
  showDialog(closeButton(), h('h2', {}, `Account ${meta.user}`), error, ssoOnly, sso, changePassword, body,
    h('div', { class: 'dialog-actions' }, h('button', {
      onclick: async () => {
        await api('POST', 'logout');
        location.reload();
      },
    }, 'Log out')));
  drawTOTP().catch(err => error.replaceChildren(errorNote(err)));
}

function usersSection() {
  const notice = h('div');
  const table = dataTable({
    search: 'Search users',
    empty: 'No users',
    columns: [
      { key: 'name', label: 'User', class: 'mono', search: r => r.name },
      { key: 'role', label: 'Role', search: r => r.role, render: r => h('span', { class: 'tag' }, r.role) },
      { key: 'mfa', label: '2FA', render: r => r.mfa ? state('ok', 'on') : state('neutral', 'off') },
      { key: 'sso', label: 'Single sign-on', render: r => r.sso ? state('ok', 'linked') : '–' },
      { key: 'created', label: 'Created', class: 'mono', render: r => fmtShort(r.created) },
    ],
    actions: [r => h('button', { class: 'small', onclick: () => userDialog(r, load) }, 'Edit'),
      r => r.name === meta.user ? null : h('button', {
        class: 'small danger',
        onclick: () => confirmDialog('Delete user', `Really delete ${r.name}? Their sessions end at once.`, 'Delete', async () => {
          await api('DELETE', 'users/' + encodeURIComponent(r.name));
          closeDialog();
          load();
        }),
      }, 'Delete')],
  });
  const load = async () => {
    try {
      table.setRows(await api('GET', 'users'));
      notice.replaceChildren();
    } catch (err) {
      notice.replaceChildren(errorNote(err));
    }
  };
  load();
  return h('section', { id: 'users', class: 'settings-users' },
    h('div', { class: 'page-head' }, h('h2', {}, 'Users')),
    h('p', { class: 'muted' }, 'Admins may change everything, viewers only look. Every user changes their own password and 2FA in the account menu.'),
    notice, table.el,
    h('div', { class: 'dialog-actions' }, h('button', { class: 'primary', type: 'button', onclick: () => userDialog(null, load) }, 'New user')));
}

const SCOPES = { read: 'read: devices, leases and server state', disconnect: 'disconnect: read, and disconnect WiFi clients' };

function tokensSection() {
  const notice = h('div');
  const table = dataTable({
    search: 'Search API tokens',
    empty: 'No API tokens',
    columns: [
      { key: 'name', label: 'Token', class: 'mono', search: r => r.name },
      { key: 'scope', label: 'Scope', search: r => r.scope, render: r => h('span', { class: 'tag' }, r.scope) },
      { key: 'createdBy', label: 'Created by', class: 'mono', search: r => r.createdBy },
      { key: 'created', label: 'Created', class: 'mono', render: r => fmtShort(r.created) },
    ],
    actions: [r => h('button', {
      class: 'small danger',
      onclick: () => confirmDialog('Delete API token', `Really delete ${r.name}? The program that uses it loses access at once.`, 'Delete', async () => {
        await api('DELETE', 'tokens/' + encodeURIComponent(r.name));
        closeDialog();
        load();
      }),
    }, 'Delete')],
  });
  const load = async () => {
    try {
      table.setRows(await api('GET', 'tokens'));
      notice.replaceChildren();
    } catch (err) {
      notice.replaceChildren(errorNote(err));
    }
  };
  load();
  return h('section', { id: 'tokens', class: 'settings-users' },
    h('div', { class: 'page-head' }, h('h2', {}, 'API tokens')),
    h('p', { class: 'muted' }, 'A token lets a program such as Home Assistant read devices, leases and the state of the servers, without an account. It works until it is deleted.'),
    notice, table.el,
    h('div', { class: 'dialog-actions' }, h('button', { class: 'primary', type: 'button', onclick: () => tokenDialog(load) }, 'New token')));
}

function tokenDialog(reload) {
  const error = h('div');
  const name = h('input', { required: true, autocomplete: 'off' });
  const scope = h('select', {}, Object.entries(SCOPES).map(([value, label]) => h('option', { value }, label)));
  const save = async event => {
    event.preventDefault();
    try {
      const { token } = await api('POST', 'tokens', { name: name.value, scope: scope.value });
      const secret = h('input', { class: 'mono', readonly: true, value: token, onfocus: () => secret.select() });
      showDialog(h('h2', {}, `API token ${name.value}`),
        h('div', { class: 'note warn' }, 'Copy the token now, it is not shown again.'),
        authField('Token', secret),
        h('div', { class: 'dialog-actions' }, h('button', { class: 'primary', type: 'button', onclick: closeDialog }, 'Done')));
      secret.focus();
      reload();
    } catch (err) {
      error.replaceChildren(errorNote(err));
    }
  };
  showDialog(h('h2', {}, 'New API token'), error, h('form', { onsubmit: save },
    authField('Name', name), authField('Scope', scope),
    h('div', { class: 'dialog-actions' }, h('button', { type: 'button', onclick: closeDialog }, 'Cancel'),
      h('button', { class: 'primary', type: 'submit' }, 'Create'))));
}

function userDialog(existing, reload) {
  const error = h('div');
  const name = h('input', { value: existing?.name ?? '', disabled: !!existing, required: true, autocomplete: 'off' });
  const role = h('select', {}, h('option', { value: 'viewer' }, 'viewer'), h('option', { value: 'admin' }, 'admin'));
  role.value = existing?.role ?? 'viewer';
  const password = h('input', { type: 'password', autocomplete: 'new-password', minlength: '12', required: !existing });
  // the own password and 2FA go through the account menu
  const own = existing?.name === meta.user;
  const reset = existing?.mfa && !own ? h('input', { type: 'checkbox' }) : null;
  const unlink = existing?.sso ? h('input', { type: 'checkbox' }) : null;
  const save = async event => {
    event.preventDefault();
    try {
      if (existing) {
        await api('PUT', 'users/' + encodeURIComponent(existing.name), { role: role.value, password: own ? '' : password.value, resetTotp: !!reset?.checked, unlinkSso: !!unlink?.checked });
      } else {
        await api('POST', 'users', { name: name.value, role: role.value, password: password.value });
      }
      closeDialog();
      reload();
    } catch (err) {
      error.replaceChildren(errorNote(err));
    }
  };
  showDialog(h('h2', {}, existing ? `Edit ${existing.name}` : 'New user'), error, h('form', { onsubmit: save },
    authField('User name', name), authField('Role', role),
    own ? h('p', { class: 'muted' }, 'Your own password and 2FA are changed in the account menu.')
      : authField(existing ? 'New password, empty keeps the current one' : 'Password, at least 12 characters', password),
    reset ? h('label', { class: 'check' }, reset, ' Reset 2FA (lost device)') : null,
    unlink ? h('label', { class: 'check' }, unlink, ' Unlink single sign-on, so that the next login of this name links anew') : null,
    h('div', { class: 'dialog-actions' }, h('button', { type: 'button', onclick: closeDialog }, 'Cancel'),
      h('button', { class: 'primary', type: 'submit' }, 'Save'))));
}

async function start() {
  themeControls();
  let session;
  try {
    session = await api('GET', 'session');
  } catch (err) {
    view.replaceChildren(errorNote(err));
    return;
  }
  ssoInfo = session.sso || null;
  if (!session.user) {
    if (session.setup) setupView(session);
    else loginView(session);
    return;
  }
  try {
    meta = await api('GET', 'meta');
  } catch (err) {
    view.replaceChildren(errorNote(err));
    return;
  }
  const groups = [
    [['dashboard', 'Dashboard']],
    [['leases', 'Leases'], ['reservations', 'Reservations'], meta.devices && ['devices', 'Devices']],
    [['classes', 'Classes'], ['subnets', 'Network']],
    [['health', 'Health']],
    [['servers', 'Servers'], meta.writable && ['audit', 'Audit log']],
    [meta.writable && ['settings', 'Settings']],
  ].map(group => group.filter(Boolean)).filter(group => group.length);
  document.getElementById('nav').replaceChildren(...groups.map(group => h('div', { class: 'nav-group' },
    group.map(([page, label]) => h('a', { href: '#/' + page, 'data-page': page }, label)))));
  /** @type {HTMLElement} */ (document.querySelector('.brand')).title = 'Kea Roost ' + meta.version;
  document.getElementById('about').replaceChildren('Kea Roost ', h('span', { class: 'mono' }, meta.version || 'dev'), ' · ',
    h('a', { href: 'https://github.com/vgropp/kea-roost', target: '_blank', rel: 'noopener noreferrer' }, 'GitHub'), ' · MIT License');
  document.getElementById('server-chip').replaceChildren();
  document.getElementById('account').replaceChildren(h('button', { class: 'small account-button', title: 'Password, 2FA, log out', onclick: accountDialog },
    meta.user, meta.writable ? null : h('span', { class: 'tag' }, 'viewer')));
  window.addEventListener('hashchange', route);
  route();
  // back from linking the account with single sign-on: the account menu tells how it went
  const reason = new URLSearchParams(location.search).get('sso');
  if (reason) {
    history.replaceState(null, '', location.pathname + location.hash);
    accountDialog(reason === 'linked' ? h('div', { class: 'note ok' }, 'Your account is linked: you can log in with single sign-on now.')
      : h('div', { class: 'note crit' }, Object.hasOwn(SSO_ERRORS, reason) ? SSO_ERRORS[reason] : SSO_ERRORS.failed));
  }
}

start();
