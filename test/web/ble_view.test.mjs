// Tests of the pure formatting helpers of the homed-web BLE plugin.
// Run: node --test test/web/
import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import vm from 'node:vm';

const source = fs.readFileSync(new URL('../../homed-web/plugin/js/ble.js', import.meta.url), 'utf8');
const context = vm.createContext({ DeviceService: class {}, registerPlugin() {} });
vm.runInContext(source + '\nthis.BLEView = BLEView; this.BLE = BLE;', context);
const view = context.BLEView;

test('rssi colour levels', () => {
    assert.equal(view.rssiClass(-50), 'success');
    assert.equal(view.rssiClass(-70), 'success');
    assert.equal(view.rssiClass(-71), 'warning');
    assert.equal(view.rssiClass(-85), 'warning');
    assert.equal(view.rssiClass(-86), 'error');
});

test('missing values give null (older ble2homed messages)', () => {
    assert.equal(view.rssi(undefined), null);
    assert.equal(view.rssi(null), null);
    assert.equal(view.source(undefined), null);
    assert.equal(view.source(''), null);
    assert.equal(view.rate(undefined), null);
    assert.equal(view.featureFlags(undefined), null);
    assert.equal(view.featureFlags(0), null);
    assert.equal(view.device({}), null);
    assert.equal(view.sourceType(undefined), null);
});

test('rssi markup', () => {
    assert.equal(view.rssi(-63), '<span class="success">-63</span>');
    assert.equal(view.rssi(-90, true), '<span class="error">-90</span> dBm');
});

test('feature flags', () => {
    assert.deepEqual([...view.featureList(0x21)], ['passive scan', 'raw advertisements']);
    assert.equal(view.featureFlags(0x63), '<span title="passive scan, active connections, raw advertisements, state and mode">0x63</span>');
});

test('source fields', () => {
    assert.equal(view.sourceType('local'), 'adapter');
    assert.equal(view.sourceType('esphome'), 'Bluetooth proxy');
    assert.equal(view.sourceType('adv2eth'), 'Bluetooth proxy');
    assert.equal(view.sourceKind({ type: 'esphome' }), 'Bluetooth proxy <span class="shade">ESPHome</span>');
    assert.equal(view.sourceKind({ type: 'adv2eth' }), 'Bluetooth proxy <span class="shade">WCHBLE2ETH</span>');
    assert.equal(view.sourceKind({ type: 'esphome', discovered: true }), 'Bluetooth proxy <span class="shade">ESPHome</span> <span class="shade" title="found over mDNS">auto</span>');
    assert.equal(view.sourceKind({ type: 'local' }), 'adapter');
    assert.equal(view.rate(12.345), '12.3');
    assert.equal(view.rate(0), '0.0');
    assert.equal(view.device({ name: 'uzg-01', version: '2025.1.0' }), 'uzg-01 2025.1.0');
});

test('status devices use their address as the device id', () => {
    context.Device = class {
        constructor(service, id) {
            this.service = service;
            this.id = id;
        }
    };

    const service = Object.create(context.BLE.prototype);
    service.devices = {};
    service.sources = [];
    service.service = 'ble';
    service.page = null;
    service.controller = {
        service: 'ble',
        socket: {subscribe() {}},
        showPage() {}
    };
    service.updatePage = () => {};
    service.parseMessage(['status'], {
        devices: [{address: 'aa:bb:cc:dd:ee:ff', name: 'Sensor'}],
        names: false,
        permitJoin: true,
        sources: [],
        version: 'test'
    });

    assert.ok(service.devices['aa:bb:cc:dd:ee:ff']);
    assert.equal(service.devices['aa:bb:cc:dd:ee:ff'].info.id, 'aa:bb:cc:dd:ee:ff');
});

test('device list displays address-based and legacy id-based status devices', () => {
    context.Device = class {
        constructor(service, id) {
            this.service = service;
            this.id = id;
            this.endpoints = {};
        }
    };
    const subscriptions = [];
    let rows = [];
    context.empty = '-';
    context.localStorage = {getItem() { return null; }};
    context.sortTable = () => {};
    context.addTableSearch = () => {};
    context.loadHTML = (file, service, content, callback) => {
        rows = [];
        const body = {insertRow() {
            const row = {
                dataset: {},
                classList: {add() {}},
                cells: [],
                addEventListener() {},
                insertCell() {
                    const cell = {classList: {add() {}}, dataset: {}};
                    this.cells.push(cell);
                    return cell;
                }
            };
            rows.push(row);
            return row;
        }};
        const table = {querySelector() { return body; }, querySelectorAll() { return []; }};
        content.querySelector = () => table;
        callback.call(service);
    };

    const service = Object.create(context.BLE.prototype);
    service.devices = {};
    service.sources = [];
    service.service = 'ble';
    service.page = null;
    service.content = {};
    service.controller = {
        service: 'ble',
        socket: {subscribe(topic) { subscriptions.push(topic); }},
        showPage() { service.showDeviceList(); }
    };
    service.updatePage = () => {};
    const status = {
        devices: [
            {address: 'a4:c1:38:27:d1:8d', name: 'ATC_27D18D'},
            {id: 'legacy-id', name: 'Legacy'}
        ],
        sources: [{id: 'local', type: 'local', name: 'hci0', online: true}],
        permitJoin: true
    };

    service.parseMessage(['status'], status);
    assert.deepEqual(rows.map(row => row.cells[0].innerHTML), ['hci0', 'ATC_27D18D', 'Legacy']);
    assert.deepEqual(rows.slice(1).map(row => row.dataset.device), [
        'ble/a4:c1:38:27:d1:8d', 'ble/legacy-id'
    ]);
    assert.ok(subscriptions.includes('device/ble/a4:c1:38:27:d1:8d'));
    assert.ok(subscriptions.includes('expose/ble/a4:c1:38:27:d1:8d'));

    service.parseMessage(['status'], {
        ...status,
        devices: [{address: 'a4:c1:38:27:d1:8d', name: 'ATC_27D18D'}]
    });
    assert.deepEqual(rows.map(row => row.cells[0].innerHTML), ['hci0', 'ATC_27D18D']);
});

test('online local sources use an online indicator instead of relative seen time', () => {
    assert.equal(view.sourceOnline(true), '<i class="mdi-check-circle success" title="online"></i>');
    assert.equal(view.sourceOnline(false), null);
});

test('strings from MQTT are escaped', () => {
    assert.equal(view.source('<b>x</b>'), '&lt;b&gt;x&lt;/b&gt;');
    assert.equal(view.escape('a "b" & \'c\''), 'a &quot;b&quot; &amp; &#39;c&#39;');
});

test('device rssi comes from the rssi expose', () => {
    assert.equal(view.deviceRssi({ endpoints: { common: { properties: { temperature: 21 } } } }), null);
    assert.equal(view.deviceRssi({ endpoints: { common: { properties: { rssi: -77 } } } }), -77);
    assert.equal(view.deviceRssi(undefined), null);
});

test('device power shows battery percentage or no value', () => {
    assert.equal(view.devicePower({ endpoints: { common: { properties: { battery: 27 } } } }), '27%');
    assert.equal(view.devicePower({ endpoints: { common: { properties: { battery_level: 0 } } } }), '0%');
    assert.equal(view.devicePower({ endpoints: {} }), null);
});

test('device add and edit forms work without real-device binding fields', () => {
    const html = fs.readFileSync(new URL('../../homed-web/plugin/html/ble/deviceEdit.html', import.meta.url), 'utf8');
    assert.doesNotMatch(html, /name="(?:bindings|availabilityTopic|availabilityPattern)"/);

    const selectors = ['.data', '.name', 'input[name="name"]', 'textarea[name="note"]',
        'input[name="id"]', 'input[name="exposes"]', 'textarea[name="options"]',
        'input[name="real"]', 'input[name="discovery"]', 'input[name="cloud"]',
        'input[name="active"]', '.save', '.cancel', 'form'];
    const elements = Object.fromEntries(selectors.map(selector => [selector, {
        addEventListener(event, callback) { this[event] = callback; },
        classList: {add() {}, remove() {}}
    }]));
    context.modal = {querySelector(selector) {
        assert.ok(elements[selector], 'unexpected selector ' + selector);
        return elements[selector];
    }};
    context.loadHTML = (file, service, element, callback) => callback.call(service);
    context.showModal = () => {};
    context.randomString = () => 'test';
    context.formData = () => ({name: 'Sensor', id: 'sensor', exposes: 'battery, rssi', real: true});
    const service = Object.create(context.BLE.prototype);
    const commands = [];
    service.serviceCommand = command => commands.push(command);
    service.names = false;

    service.showDeviceEdit({id: 'sensor', info: {id: 'sensor', name: 'Sensor', exposes: ['battery'], real: true}});
    elements['.save'].click();
    service.showDeviceEdit();
    elements['.save'].click();
    assert.equal(commands[0].device, 'sensor');
    assert.equal(commands[1].device, null);
    assert.deepEqual([...commands[0].data.exposes], ['battery', 'rssi']);
    assert.equal(commands[0].data.real, true);

    context.formData = () => ({name: 'Sensor', id: 'sensor', exposes: ' , ', real: true});
    service.showDeviceEdit({id: 'sensor', info: {id: 'sensor', name: 'Sensor', exposes: ['battery'], real: true}});
    elements['.save'].click();
    assert.deepEqual([...commands[2].data.exposes], []);
});

test('map nodes and links', () => {
    const devices = {
        a: { id: 'a', info: { name: 'Kitchen', links: { local: -60, hall: -88 } } },
        b: { id: 'b', info: { name: 'Old' } },
        c: { id: 'c', info: { name: 'Off', active: false, links: { local: -50 } } },
    };
    const sources = [
        { id: 'local', type: 'local', online: true },
        { id: 'hall', type: 'esphome', online: true },
        { id: 'garage', type: 'adv2eth', online: false },
    ];
    const data = JSON.parse(JSON.stringify(view.mapData(devices, sources)));
    assert.deepEqual(data.nodes.map(n => [n.id, n.type]), [
        ['source:local', 0], ['source:hall', 1], ['source:garage', 1], ['device:a', 2], ['device:b', 2],
    ]);
    assert.equal(data.nodes[1].subtype, 'ESPHome');
    assert.equal(data.nodes[2].subtype, 'WCHBLE2ETH');
    assert.deepEqual(data.links, [
        { source: 'source:local', target: 'device:a', rssi: -60 },
        { source: 'source:hall', target: 'device:a', rssi: -88 },
    ]);
    // A source missing from the list (older status) is still drawn.
    const lone = JSON.parse(JSON.stringify(view.mapData({ a: { id: 'a', info: { links: { attic: -70 } } } }, undefined)));
    assert.deepEqual(lone.nodes.map(n => [n.id, n.type, n.online]), [['device:a', 2, undefined], ['source:attic', 1, false]]);
});
