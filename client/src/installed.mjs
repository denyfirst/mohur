// The installed app's first step. main.mjs imports it before anything else of
// its own, because libsignal reads the environment as soon as it is imported.
import { app, dialog } from 'electron';
import { expected, forgetSettings } from './core/outside.mjs';

if (app.isPackaged) {
  forgetSettings(process.env);
  // Chromium acts on its switches later, so nothing has listened yet.
  if (!expected(process.argv.slice(1))) {
    dialog.showErrorBox('Mohur cannot start', 'Mohur was started with extra settings, which it does not take. Start it from the Start menu.\n\nIf you did that already, tell your admin: something on this computer changes how Mohur starts.');
    process.exit(1);
  }
}
