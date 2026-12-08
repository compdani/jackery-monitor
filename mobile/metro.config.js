const path = require('path');
const { getDefaultConfig } = require('expo/metro-config');
const config = getDefaultConfig(__dirname);
// The dependency-free SSE transport is shared with the Svelte web frontend.
config.watchFolders = [...(config.watchFolders || []), path.resolve(__dirname, '../ui/src/lib')];
module.exports = config;
