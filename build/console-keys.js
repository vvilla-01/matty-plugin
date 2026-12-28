// The keys of plugin.json's settings, by section, for the web bundle and the
// lab (webapp/src/console/index.tsx): [["origin", ["BroadcastBoxURL", …]], …].
const {settings_schema: schema} = require('../plugin.json');

module.exports = JSON.stringify(schema.sections.map(({key, settings}) => [key, settings.map((setting) => setting.key)]));
