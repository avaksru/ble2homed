// Pure formatting helpers of the BLE plugin. They return null when there is
// nothing to show, so callers can fall back to the homed-web "empty" marker
// (messages of older ble2homed versions have no rssi/source/sources/links).
const BLEView =
{
    // Bits of the ESPHome Bluetooth proxy feature flags (BluetoothProxyFeature)
    featureNames: ['passive scan', 'active connections', 'remote caching', 'pairing', 'cache clearing', 'raw advertisements', 'state and mode', 'connection params'],

    escape(value)
    {
        return String(value).replace(/[&<>"']/g, c => ({'&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;'})[c]);
    },

    // Colour class for an RSSI value in dBm
    rssiClass(rssi)
    {
        if (typeof rssi != 'number')
            return null;

        if (rssi >= -70)
            return 'success';

        return rssi >= -85 ? 'warning' : 'error';
    },

    rssi(rssi, unit = false)
    {
        let color = BLEView.rssiClass(rssi);

        if (!color)
            return null;

        return '<span class="' + color + '">' + rssi + '</span>' + (unit ? ' dBm' : '');
    },

    source(id)
    {
        return id ? BLEView.escape(id) : null;
    },

    sourceType(type)
    {
        switch (type)
        {
            case 'local':   return 'adapter';
            case 'esphome': return 'ESPHome';
            case 'adv2eth': return 'WCHBLE2ETH';
            default:        return type ? BLEView.escape(type) : null;
        }
    },

    // Type of a source, with an "auto" mark for proxies found over mDNS
    sourceKind(source)
    {
        let type = BLEView.sourceType(source.type);

        if (!source.discovered)
            return type;

        return (type ?? '') + ' <span class="shade" title="found over mDNS">auto</span>';
    },

    featureList(flags)
    {
        return BLEView.featureNames.filter((name, bit) => flags & (1 << bit));
    },

    featureFlags(flags)
    {
        if (!flags)
            return null;

        return '<span title="' + BLEView.featureList(flags).join(', ') + '">0x' + flags.toString(16).toUpperCase() + '</span>';
    },

    // RSSI of a device: the "rssi" expose value of any endpoint
    deviceRssi(device)
    {
        for (let endpoint of Object.values(device?.endpoints ?? {}))
            if (typeof endpoint?.properties?.rssi == 'number')
                return endpoint.properties.rssi;

        return null;
    },

    // Nodes and links of the map: the local adapter (type 0), the proxies
    // (type 1) and the active devices (type 2); a link means the source
    // hears the device, with the averaged RSSI it reports. Devices from
    // older ble2homed versions have no links and are drawn alone.
    mapData(devices, sources)
    {
        let data = {nodes: new Array(), links: new Array()};
        let known = new Set();

        function addSource(id, type, online)
        {
            if (known.has(id))
                return;

            known.add(id);
            data.nodes.push({id: 'source:' + id, name: id, type: type == 'local' ? 0 : 1, online: online});
        }

        (sources ?? []).forEach(source => { if (source?.id) addSource(source.id, source.type, source.online); });

        Object.values(devices ?? {}).filter(device => !device.info?.hasOwnProperty('active') || device.info.active).forEach(device =>
        {
            data.nodes.push({id: 'device:' + device.id, name: device.info?.name ?? device.id, type: 2, device: device.id});

            Object.entries(device.info?.links ?? {}).forEach(([id, rssi]) =>
            {
                // A source that left the list since the device was heard
                addSource(id, id == 'local' ? 'local' : 'esphome', false);
                data.links.push({source: 'source:' + id, target: 'device:' + device.id, rssi: typeof rssi == 'number' ? rssi : null});
            });
        });

        return data;
    },

    rate(rate)
    {
        return typeof rate == 'number' ? rate.toFixed(1) : null;
    },

    device(source)
    {
        let list = [source.name, source.version, source.model].filter(item => item).map(item => BLEView.escape(item));
        return list.length ? list.join(' ') : null;
    }
};

class BLE extends DeviceService
{
    static serviceName = 'ble';
    static shortName = 'ble';

    // Иконка Bluetooth вместо несуществующего в HOMEd web класса icon-enable
    static permitJoinIcon = 'mdi-bluetooth';

    // Мигание вдвое медленнее статусного светодиода homed-zigbee (500 мс):
    // 1000 мс на состояние, полный цикл 2 с — легко отличить от привязки ZigBee
    static permitJoinBlinkInterval = 1000;

    permitJoin = false;
    permitJoinBlink = false;

    // Advertisement sources from status/ble (empty for older ble2homed)
    sources = new Array();
    page = null;

    constructor(controller, instance)
    {
        super(controller, 'ble', instance);
        this.intervals.push(setInterval(function() { this.updateLastSeen(); }.bind(this), 100));
        this.intervals.push(setInterval(function() { this.blinkPermitJoin(); }.bind(this), BLE.permitJoinBlinkInterval));
    }

    blinkPermitJoin()
    {
        if (!this.permitJoin || this.controller.service != this.service)
            return;

        this.permitJoinBlink = !this.permitJoinBlink;
        this.updatePermitJoinIndicator();
    }

    updatePermitJoinIndicator()
    {
        let item = document.querySelector('#permitJoin');
        if (!item)
            return;

        // Пока Join включён — оранжевый мигающий индикатор, иначе серый
        let active = this.permitJoin && !this.permitJoinBlink;
        let color = active ? 'warning' : 'shade';

        item.className = color;
        item.querySelector('i').className = BLE.permitJoinIcon + ' ' + color;
        item.title = this.permitJoin ? 'Permit Join: ON' : 'Permit Join: OFF';
    }

    updateLastSeen()
    {
        if (this.controller.service != this.service)
            return;

        Object.keys(this.devices).forEach(id =>
        {
            let value = timeInterval(Date.now() / 1000 - this.devices[id].lastSeen);
            
            // Обновление в списке устройств
            let cell = document.querySelector('tr[data-device="' + this.service + '/' + id + '"] .lastSeen');
            if (cell && cell.innerHTML != value) {
                cell.dataset.value = this.devices[id].lastSeen;
                cell.innerHTML = value;
            }
            
            // Обновление на странице информации об устройстве
            let infoCell = document.querySelector('.deviceInfo .lastSeen');
            if (infoCell && this.device && this.device.id == id && infoCell.innerHTML != value) {
                infoCell.innerHTML = value;
                infoCell.classList.remove('right');
                infoCell.classList.add('left');
            }
        });

        // Last advertisement of each source on the Sources page
        document.querySelectorAll('.sourceList td.lastSeen').forEach(cell =>
        {
            if (!cell.dataset.value)
                return;

            let value = timeInterval(Date.now() / 1000 - cell.dataset.value);

            if (cell.innerHTML != value)
                cell.innerHTML = value;
        });
    }

    // Shows the RSSI and the source of a device in the list and on its page
    updateSignal(device)
    {
        let value = BLEView.deviceRssi(device);
        let rssi = BLEView.rssi(value) ?? empty;
        let source = BLEView.source(device.source) ?? empty;
        let row = document.querySelector('tr[data-device="' + this.service + '/' + device.id + '"]');

        if (row)
        {
            let cell = row.querySelector('.rssi');

            if (cell && cell.innerHTML != rssi)
                cell.innerHTML = rssi;

            cell = row.querySelector('.source');

            if (cell && cell.innerHTML != source)
                cell.innerHTML = source;
        }

        // The RSSI is shown once, as the rssi expose; colour its value
        document.querySelectorAll('tr[data-device="' + this.service + '/' + device.id + '"] td.value[data-property="rssi"]').forEach(cell =>
        {
            cell.classList.remove('success', 'warning', 'error');

            if (BLEView.rssiClass(value))
                cell.classList.add(BLEView.rssiClass(value));
        });

        if (this.device != device || !this.content.querySelector('.deviceInfo'))
            return;

        this.content.querySelector('.deviceInfo .advSource').innerHTML = source;
    }

updatePage()
    {
        document.querySelector('#serviceVersion').innerHTML = this.version ? 'BLE ' + this.version : '<i>unknown</i>';
        this.updatePermitJoinIndicator();
    }

    parseMessage(list, message)
    {
        if (list[0] == 'status')
        {
            let check = Object.keys(this.devices).length ? false : true;

            this.names = message.names;
            this.version = message.version;
            this.permitJoin = message.permitJoin === true;
            this.sources = Array.isArray(message.sources) ? message.sources : new Array();

            if (this.controller.service == this.service && this.page == 'sources')
                this.updateSourceList();

            if (!this.permitJoin)
                this.permitJoinBlink = false;

            message.devices.forEach(device =>
            {
                if (!device.name)
                    device.name = device.id;

                if (!this.devices[device.id])
                {
                    let topics = [device.id];
                    if (device.name && device.name !== device.id)
                        topics.push(device.name);

                    this.devices[device.id] = new Device(this.service, device.id);
                    topics.forEach(topic =>
                    {
                        this.controller.socket.subscribe('expose/' + this.service + '/' + topic);
                        this.controller.socket.subscribe('device/' + this.service + '/' + topic);
                    });

                    check = true;
                }

                this.devices[device.id].info = device;

                if (this.controller.service != this.service || this.devices[device.id] != this.device)
                    return;

                this.showDeviceInfo(this.device);
            });

            Object.keys(this.devices).forEach(id =>
            {
                if (message.devices.filter(device => device.id == id).length)
                    return;

                delete this.devices[id];
                check = true;
            });

            if (this.controller.service == this.service)
            {
                if (check && this.page != 'sources')
                    this.controller.showPage(this.service);

                this.updatePage();
            }

            return;
        }

        // device/ble/<id> carries the best source since ble2homed with
        // several sources (older messages: unknown). The RSSI comes only
        // from the rssi expose (fd/ble/<id>); an rssi in device/ble/<id> of
        // older versions is ignored.
        if (list[0] == 'device')
        {
            let device = this.findDevice(this.instance ? list[3] : list[2]);

            if (device && message?.source)
                device.source = message.source;
        }

        super.parseMessage(list, message);

        if (list[0] == 'device' || (list[0] == 'fd' && typeof message?.rssi == 'number'))
        {
            let device = this.findDevice(this.instance ? list[3] : list[2]);

            if (device)
                this.updateSignal(device);
        }
    }

showPage(data)
    {
        let menu = document.querySelector('.menu');
        let list = data ? data.split('=') : new Array();
        let device;

        menu.innerHTML  = '<span id="list"><i class="mdi-menu"></i> List</span>';
        menu.innerHTML += '<span id="add"><i class="mdi-plus"></i> Add</span>';
        menu.innerHTML += '<span id="import" class="mobileHidden"><i class="mdi-upload"></i> Import</span>';
        menu.innerHTML += '<span id="sources"><i class="mdi-access-point-network"></i> Sources</span>';
        menu.innerHTML += '<span id="map"><i class="mdi-asterisk"></i> Map</span>';
        menu.innerHTML += '<span id="permitJoin"><i class="' + BLE.permitJoinIcon + '"></i> Permit Join</span>';

menu.querySelector('#list').addEventListener('click', function() { this.controller.showPage(this.service); }.bind(this));
        menu.querySelector('#add').addEventListener('click', function() { this.showDeviceEdit(); }.bind(this));
        menu.querySelector('#map').addEventListener('click', function() { this.controller.showPage(this.service + '?map'); }.bind(this));
        menu.querySelector('#sources').addEventListener('click', function() { this.controller.showPage(this.service + '?sources'); }.bind(this));
        menu.querySelector('#permitJoin').addEventListener('click', function() { menu.querySelector('#permitJoin i').className = BLE.permitJoinIcon; this.serviceCommand({action: 'togglePermitJoin'}); }.bind(this));

        menu.querySelector('#import').addEventListener('click', function()
        {
            loadFile(function(data)
            {
                let random = randomString(4);
                this.serviceCommand({action: 'updateDevice', data: {cloud: false, discovery: false, name: 'Device ' + random, id: 'device_' + random, ...data}});

            }.bind(this));

        }.bind(this));

        if (list[0] == 'device')
            device = this.devices[list[1]];

        this.page = ['sources', 'map'].includes(list[0]) ? list[0] : null;

        if (this.page == 'sources')
            this.showSourceList();
        else if (this.page == 'map')
            this.showDeviceMap();
        else if (device)
            this.showDeviceInfo(device);
        else
            this.showDeviceList();

        this.device = device;
        this.updatePage();
    }

    showDeviceInfo(device)
    {
        loadHTML('deviceInfo.html', this, this.content, function()
        {
            let table;

            this.content.querySelector('.name').innerHTML = device.info.name;
            this.content.querySelector('.edit').addEventListener('click', function() { this.showDeviceEdit(device); }.bind(this));
            this.content.querySelector('.remove').addEventListener('click', function() { this.showDeviceRemove(device); }.bind(this));

            this.updateDeviceInfo(device);
            this.updateArrowButtons(device);
            this.updateSignal(device);

            if (!device.info.active)
            {
                this.content.querySelector('.exposes').style.display = 'none';
                return;
            }

            table = this.content.querySelector('table.exposes');
            Object.keys(device.endpoints).forEach(endpointId => { device.items(endpointId).forEach(expose => { addExpose(table, device, endpointId, expose); }); });
            this.updateSignal(device);

            this.content.querySelector('.export').addEventListener('click', function()
            {
                let data = {exposes: device.info.exposes, real: device.info.real};
                let item = document.createElement("a");

                if (device.info.options)
                    data.options = device.info.options;

                if (device.info.bindings)
                    data.bindings = device.info.bindings;

                if (device.info.availabilityTopic)
                    data.availabilityTopic = device.info.availabilityTopic;

                if (device.info.availabilityPattern)
                    data.availabilityPattern = device.info.availabilityPattern;

                item.href = URL.createObjectURL(new Blob([JSON.stringify(data, null, 2)], {type: 'application/json'}));
                item.download = device.info.name + '.json';
                item.click();

            }.bind(this));
        });
    }

    showDeviceRemove(device)
    {
        loadHTML('deviceRemove.html', this, modal.querySelector('.data'), function()
        {
            modal.querySelector('.name').innerHTML = device.info.name;
            modal.querySelector('.remove').addEventListener('click', function() { this.serviceCommand({action: 'removeDevice', device: this.names ? device.info.name : device.id}, true); }.bind(this));
            modal.querySelector('.cancel').addEventListener('click', function() { showModal(false); });
            showModal(true);
        });
    }

    showDeviceList()
    {
        if (!Object.keys(this.devices).length)
        {
            this.content.innerHTML = '<div class="emptyList">' + this.service + ' devices list is empty</div>';
            return;
        }

        loadHTML('deviceList.html', this, this.content, function()
        {
            let table = this.content.querySelector('.deviceList table');

            Object.keys(this.devices).forEach(id =>
            {
                let device = this.devices[id];
                let row = table.querySelector('tbody').insertRow();

                row.dataset.device = this.service + '/' + device.id;
                row.addEventListener('click', function() { this.controller.showPage(this.service + '?device=' + device.id); }.bind(this));

                for (let i = 0; i < 9; i++)
                {
                    let cell = row.insertCell();

                    switch (i)
                    {
                        case 0:

                            cell.innerHTML = device.info.name;
                            cell.colSpan = 2;

                            if (device.info.note)
                                row.title = device.info.note;

                            break;

                        case 1: cell.innerHTML = device.id; cell.classList.add('mobileHidden'); break;
                        case 2:
                        {
                            let exposeCount = Array.isArray(device.info.exposes) ? device.info.exposes.length : 0;
                            cell.innerHTML = '<span class="value">' + exposeCount + '</span>';
                            cell.classList.add('center');
                            break;
                        }
                        case 3: cell.innerHTML = this.parseValue(device.info, 'real'); cell.classList.add('center'); break;
                        case 4: cell.innerHTML = this.parseValue(device.info, 'discovery'); cell.classList.add('center', 'mobileHidden'); break;
                        case 5: cell.innerHTML = this.parseValue(device.info, 'cloud'); cell.classList.add('center', 'mobileHidden'); break;
                        case 6: cell.innerHTML = BLEView.source(device.source) ?? empty; cell.classList.add('source', 'mobileHidden'); break;
                        case 7: cell.innerHTML = BLEView.rssi(BLEView.deviceRssi(device)) ?? empty; cell.classList.add('rssi', 'center'); break;
                        case 8: cell.innerHTML = empty; cell.classList.add('lastSeen', 'right'); break;
                    }
                }
            });

            table.querySelectorAll('th.sort').forEach(cell => cell.addEventListener('click', function() { let once = cell.classList.contains('once'); sortTable(table, this.dataset.index, true, once); if (!once) localStorage.setItem('homedBLESort', this.dataset.index); }) );
            sortTable(table, localStorage.getItem('homedBLESort') ?? 0);
            addTableSearch(table, 'devices', 'device', 10, [0, 1, 6]);
        });
    }

    // Map of the sources and the devices they hear, drawn like the ZigBee
    // map of homed-web (its d3 force layout and .deviceMap styles). It shows
    // visibility only, from the "links" of status/ble, not live activity.
    showDeviceMap()
    {
        loadHTML('deviceMap.html', this, this.content, function()
        {
            let map, width, height, link, text, node;
            let data = BLEView.mapData(this.devices, this.sources);
            let drag = d3.drag();
            let simulation = d3.forceSimulation();
            let symbol = [d3.symbolStar, d3.symbolTriangle, d3.symbolCircle];
            let stroke = {success: 'var(--color-success)', warning: 'var(--color-warning)', error: 'var(--color-error)'};

            map = d3.select('.deviceMap svg');
            width = parseInt(map.style('width'));
            height = parseInt(map.style('height'));

            link = map.selectAll('.link').data(data.links).enter().append('path').attr('class', 'link').attr('id', function(d, i) { return 'bleLink' + i; }).style('stroke', function(d) { return stroke[BLEView.rssiClass(d.rssi)] ?? null; });
            text = map.selectAll('.text').data(data.links).enter().append('text').attr('class', 'text').attr('dy', -1);
            text.append('textPath').style('text-anchor', 'middle').attr('startOffset', '50%').attr('href', function(d, i) { return '#bleLink' + i; }).text(function(d) { return d.rssi ?? ''; });

            node = map.append('g').selectAll('g').data(data.nodes).enter().append('g');
            node.append('path').attr('class', 'node').attr('d', d3.symbol().size(100).type(function(d) { return symbol[d.type]; })).style('opacity', function(d) { return d.type < 2 && !d.online ? 0.4 : null; });
            node.append('text').text(function(d) { return d.name; }).attr('x', 12).attr('y', 3);
            node.append('title').text(function(d) { return d.type == 2 ? d.device : (d.type == 0 ? 'local adapter' : 'ESPHome proxy') + (d.online ? '' : ', offline'); });

            node.select('path').on('mouseenter', function(d)
            {
                text.attr('display', 'none').filter(i => i.source.id == d.id || i.target.id == d.id).attr('display', 'block');
                link.attr('display', 'none').filter(i => i.source.id == d.id || i.target.id == d.id).attr('display', 'block').classed('highlight', true);
            });

            node.select('path').on('mouseleave', function() { text.attr('display', 'block'); link.attr('display', 'block').classed('highlight', false); });
            node.select('text').on('click', function(d) { this.controller.showPage(this.service + (d.device ? '?device=' + d.device : '?sources')); }.bind(this));

            drag.on('start', function(d) { if (!d3.event.active) simulation.alphaTarget(0.1).restart(); d.fx = d.x; d.fy = d.y; });
            drag.on('drag', function(d) { d.fx = d3.event.x; d.fy = d3.event.y; });
            drag.on('end', function(d) { if (!d3.event.active) simulation.alphaTarget(0); d.fx = null; d.fy = null; });

            simulation.force('center', d3.forceCenter(width / 2, height / 2));
            simulation.force('charge', d3.forceManyBody().strength(-2000));
            simulation.force('radial', d3.forceRadial(function(d) { return d.type * 100; }, width / 2, height / 2).strength(1));
            simulation.force('link', d3.forceLink().id(function(d) { return d.id; }));

            simulation.nodes(data.nodes).on('tick', function()
            {
                link.attr('d', function(d) { return 'M ' + d.source.x + ' ' + d.source.y + ' L ' + d.target.x + ' ' + d.target.y; });
                node.attr('transform', function(d) { return 'translate(' + d.x + ',' + d.y + ')'; });
            });

            simulation.force('link').links(data.links);
            drag(node);
        });
    }

    showSourceList()
    {
        loadHTML('sourceList.html', this, this.content, function()
        {
            this.updateSourceList();
        });
    }

    // Rebuilds the Sources table from the last status/ble message
    updateSourceList()
    {
        let table = this.content.querySelector('.sourceList table');
        let note = this.content.querySelector('.sourceList .emptyList');

        if (!table)
            return;

        table.style.display = this.sources.length ? null : 'none';
        note.style.display = this.sources.length ? 'none' : null;

        let body = table.querySelector('tbody');
        body.innerHTML = null;

        this.sources.forEach(source =>
        {
            let row = body.insertRow();

            row.dataset.source = source.id;
            row.classList.add(source.online ? 'online' : 'offline');

            for (let i = 0; i < 10; i++)
            {
                let cell = row.insertCell();

                switch (i)
                {
                    case 0: cell.innerHTML = BLEView.escape(source.id); break;
                    case 1: cell.innerHTML = BLEView.sourceKind(source) ?? empty; break;
                    case 2: cell.innerHTML = source.host ? BLEView.escape(source.host) : empty; cell.classList.add('mobileHidden'); break;
                    case 3: cell.innerHTML = '<i class="' + (source.online ? 'mdi-check-circle success' : 'mdi-close-circle error') + '" title="' + (source.online ? 'online' : 'offline') + '"></i>'; cell.classList.add('center'); break;
                    case 4: cell.innerHTML = BLEView.device(source) ?? empty; cell.classList.add('mobileHidden'); break;
                    case 5: cell.innerHTML = BLEView.featureFlags(source.featureFlags) ?? empty; cell.classList.add('center', 'mobileHidden'); break;
                    case 6: cell.innerHTML = source.type == 'esphome' ? '<i class="' + (source.encrypted ? 'mdi-lock success' : 'mdi-lock-off-outline shade') + '" title="' + (source.encrypted ? 'encrypted' : 'plain') + '"></i>' : empty; cell.classList.add('center'); break;
                    case 7: cell.innerHTML = BLEView.rate(source.rate) ?? empty; cell.classList.add('center'); break;
                    case 8: cell.innerHTML = source.lastSeen ? timeInterval(Date.now() / 1000 - source.lastSeen) : empty; cell.dataset.value = source.lastSeen ?? ''; cell.classList.add('lastSeen', 'right'); break;
                    case 9: cell.innerHTML = source.lastError ? '<span class="error">' + BLEView.escape(source.lastError) + '</span>' : empty; cell.classList.add('mobileHidden'); break;
                }
            }
        });
    }

    showDeviceEdit(device)
    {
        let add = false;

        if (!device)
        {
            let random = randomString(4);
            device = {info: {name: 'Device ' + random, id: 'device_' + random, exposes: ['switch'], active: true}};
            add = true;
        }

        loadHTML('deviceEdit.html', this, modal.querySelector('.data'), function()
        {
            modal.querySelector('.name').innerHTML = device.info.name;
            modal.querySelector('input[name="name"]').value = device.info.name;
            modal.querySelector('textarea[name="note"]').value = device.info.note ?? '';
            modal.querySelector('input[name="id"]').value = device.info.id;
            modal.querySelector('input[name="exposes"]').value = device.info.exposes.join(', ');
            modal.querySelector('textarea[name="options"]').value = device.info.options ? JSON.stringify(device.info.options, null, 2) : '';

            modal.querySelector('.real').style.display = device.info.real ? 'block' : 'none';
            modal.querySelector('textarea[name="bindings"]').value = device.info.bindings ? JSON.stringify(device.info.bindings, null, 2) : '';
            modal.querySelector('input[name="availabilityTopic"]').value = device.info.availabilityTopic ?? '';
            modal.querySelector('textarea[name="availabilityPattern"]').value = device.info.availabilityPattern ?? '';

            modal.querySelector('input[name="real"]').checked = device.info.real;
            modal.querySelector('input[name="real"]').addEventListener('click', function() { modal.querySelector('.real').style.display = this.checked ? 'block' : 'none'; });

            modal.querySelector('input[name="discovery"]').checked = device.info.discovery;
            modal.querySelector('input[name="cloud"]').checked = device.info.cloud;
            modal.querySelector('input[name="active"]').checked = device.info.active;

            modal.querySelector('.save').addEventListener('click', function()
            {
                let form = formData(modal.querySelector('form'));

                if (form.exposes)
                    form.exposes = form.exposes.split(',').map(item =>item.trim());
                else
                    delete form.exposes;

                if (form.options)
                    try { form.options = JSON.parse(form.options); } catch { modal.querySelector('textarea[name="options"]').classList.add('error'); return; }
                else
                    delete form.options;

                if (form.bindings)
                    try { form.bindings = JSON.parse(form.bindings); } catch { modal.querySelector('textarea[name="bindings"]').classList.add('error'); return; }
                else
                    delete form.bindings;

                this.serviceCommand({action: 'updateDevice', device: add ? null : this.names ? device.info.name : device.id, data: form});

            }.bind(this));

            modal.querySelector('textarea[name="options"]').addEventListener('input', function() { this.classList.remove('error'); });
            modal.querySelector('textarea[name="bindings"]').addEventListener('input', function() { this.classList.remove('error'); });
            modal.querySelector('.cancel').addEventListener('click', function() { showModal(false); });
            showModal(true, 'input[name="name"]');
        });
    }
}

registerPlugin(BLE);
