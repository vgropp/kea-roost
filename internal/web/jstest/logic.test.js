// Unit tests of internal/web/static/logic.js: npm test
import assert from 'node:assert/strict';
import { test } from 'node:test';

import * as logic from '../static/logic.js';

const MINUTE = 60e3, HOUR = 60 * MINUTE, DAY = 24 * HOUR;

test('IPv6 addresses sort by their value, however they are written', () => {
  assert.equal(logic.ip6Key('fd00:db8::1'), 'fd000db8000000000000000000000001');
  assert.equal(logic.ip6Key('::'), '0'.repeat(32));
  assert.equal(logic.ip6Key('::1'), '0'.repeat(31) + '1');
  assert.equal(logic.ip6Key('fd00:db8:0:0:0:0:0:1'), logic.ip6Key('fd00:db8::1'));
  assert.equal(logic.ip6Key('fd00:db8:2::/56'), logic.ip6Key('fd00:db8:2::'));
  assert.equal(logic.ip6Key(undefined), '');
  const sorted = ['fd00:db8::2', 'fd00:db8::10', 'fd00:db8:1::'];
  assert.deepEqual(sorted.toReversed().toSorted((a, b) => logic.ip6Key(a).localeCompare(logic.ip6Key(b))), sorted);
});

test('IPv4 addresses sort by their value', () => {
  assert.ok(logic.ipKey('192.0.2.9') < logic.ipKey('192.0.2.10'));
  assert.ok(logic.ipKey('192.0.2.255') < logic.ipKey('192.0.3.0'));
  assert.equal(logic.ipKey(null), 0);
});

test('durations show their two largest units', () => {
  for (const [seconds, text] of [[null, '–'], [undefined, '–'], [-5, '0s'], [0, '0s'], [59, '59s'], [60, '1m 0s'], [3599, '59m 59s'],
    [3600, '1h 0m'], [86399, '23h 59m'], [86400, '1d 0h'], [10 * 86400 + 7200, '10d 2h']]) {
    assert.equal(logic.fmtDuration(seconds), text, `${seconds} seconds`);
  }
});

test('times and counts', () => {
  const noon = new Date(2026, 0, 2, 12, 34, 56);
  assert.equal(logic.fmtTime(noon), '2.1.2026 12:34:56');
  assert.equal(logic.fmtTime(null), '–');
  assert.equal(logic.fmtShort(noon), '02.01. 12:34');
  assert.equal(logic.fmtCount(null), '–');
  assert.equal(logic.fmtCount(undefined), '–');
  assert.equal(logic.fmtCount(0), '0');
});

test('the age of a device decides its state', t => {
  t.mock.timers.enable({ apis: ['Date'], now: Date.UTC(2026, 0, 2) });
  const ago = ms => new Date(Date.now() - ms).toISOString();
  assert.equal(logic.fmtAge(ago(90e3)), '1m 30s ago');
  for (const [age, key] of [[0, 'current'], [15 * MINUTE - 1, 'current'], [15 * MINUTE, 'recent'], [DAY - 1, 'recent'], [DAY, 'stale']]) {
    assert.equal(logic.seenState({ lastSeen: ago(age) }).key, key, `${age} ms`);
  }
});

test('hostnames of clients', () => {
  assert.equal(logic.shownName('nas.lan.'), 'nas.lan');
  assert.equal(logic.shownName(''), '–');
  assert.equal(logic.shownName(null), '–');
  assert.equal(logic.suggestedName(' nas.lan. '), 'nas.lan');
  assert.equal(logic.suggestedName("Anna's  phone"), 'Anna-s-phone');
  assert.equal(logic.suggestedName('<b>'), 'b');
  assert.equal(logic.suggestedName(undefined), '');
});

test('links and lists', () => {
  assert.equal(logic.searchLink('leases', 'a&b=c #1'), '#/leases?q=a%26b%3Dc%20%231');
  assert.deepEqual(logic.splitList(' 192.0.2.1 ,, 192.0.2.2,'), ['192.0.2.1', '192.0.2.2']);
  assert.deepEqual(logic.splitList(''), []);
});

test('settings of classes and reservations', () => {
  const boot = { bootFileName: 'netboot.efi', nextServer: '192.0.2.5', serverHostname: '' };
  assert.deepEqual(logic.bootTexts(boot), ['next-server=192.0.2.5', 'boot-file-name=netboot.efi']);
  assert.deepEqual(logic.bootTexts(undefined), []);
  assert.deepEqual(logic.settingTexts({ boot, options: [{ name: 'routers', data: '192.0.2.1' }, { code: 224, data: 'x' }] }),
    ['next-server=192.0.2.5', 'boot-file-name=netboot.efi', 'routers=192.0.2.1', '224=x']);
});

test('the level an option comes from', () => {
  const subnet = { options: [{ name: 'routers', source: 'subnet' }, { name: 'domain-name-servers', source: 'global' }, { name: 'custom' }] };
  assert.equal(logic.optionSource(subnet, 'routers'), 'subnet');
  assert.equal(logic.optionSource(subnet, 'domain-name-servers'), 'global');
  assert.equal(logic.optionSource(subnet, 'custom'), '');
  assert.equal(logic.optionSource(subnet, 'unknown'), '');
});

test('names of checks', () => {
  assert.equal(logic.severityWord('crit'), 'problem');
  assert.equal(logic.severityWord('other'), 'other');
  assert.equal(logic.checkLabel({ server: 'standby', name: 'Clock' }), 'standby: Clock');
  assert.equal(logic.checkLabel({ name: 'Clock' }), 'Clock');
});
