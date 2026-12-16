'use strict';
'require view';
'require fs';
'require ui';

// LuCI page "HOMEd -> BLE Service Configuration": edits the JSON config of homed-ble.
var CONFIG = '/etc/homed/homed-ble.conf';
var isReadonlyView = !L.hasViewPermission() || null;

return view.extend({
	load: function() {
		return L.resolveDefault(fs.read(CONFIG), '');
	},

	handleSave: function(ev) {
		var value = (document.querySelector('textarea').value || '');
		try {
			JSON.parse(value);
		} catch (e) {
			ui.addNotification(null, E('p', _('Configuration is not valid JSON, not saved: %s').format(e.message)), 'error');
			return Promise.resolve();
		}
		// fs.write keeps the mode (0600) of the existing file.
		return fs.write(CONFIG, value).then(function(rc) {
			document.querySelector('textarea').value = value;
			ui.addNotification(null, E('p', _('Configuration has been saved. Restart the service to apply: /etc/init.d/homed-ble restart (or it restarts on reload).')), 'info');
		}).catch(function(e) {
			ui.addNotification(null, E('p', _('Unable to save configuration: %s').format(e.message)));
		});
	},

	render: function(configuration) {
		return E([
			E('h2', _('HOMEd BLE Service Configuration')),
			E('p', { 'class': 'cbi-section-descr' },
				_('The configuration is JSON. Documentation can be found <a href="https://github.com/avaksru/ble2homed#readme" target="_blank">here</a>.')),
			E('p', {}, E('textarea', { 'style': 'width:100%;font-family:monospace', 'rows': 25, 'spellcheck': 'false', 'disabled': isReadonlyView },
				[ configuration != null ? configuration : '' ]))
		]);
	},

	handleSaveApply: null,
	handleReset: null
});
