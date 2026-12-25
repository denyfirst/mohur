// What the installed app takes from whoever starts it: a profile's name, and
// no setting of the libraries it is built from. Those are for people who work
// on such software. Here they could make the app load other code, trust other
// certificates or open itself to a debugger (S40, S64).

// Node's, Electron's, npm's, libsignal's and its loader's settings, and the
// lab's. A test holds this against what the shipped libraries read.
const SETTINGS = [
  /^(NODE|ELECTRON|NPM|LIBSIGNAL|MOHUR)_/,
  /_PREBUILD$/,
  /^(PREBUILDS_ONLY|LIBC|ARM_VERSION)$/,
];

// forgetSettings takes the settings out of env, the environment. Windows does
// not tell small letters from capitals in their names.
export function forgetSettings(env) {
  for (const name of Object.keys(env)) {
    if (SETTINGS.some((s) => s.test(name.toUpperCase()))) delete env[name];
  }
}

// expected says whether the installed app was started with nothing but a
// profile's name. Everything else on the command line is Chromium's, which has
// over a thousand switches and also takes them written /Like-This or after a
// space.
export function expected(args) {
  return args.length === 0 || (args.length === 1 && /^--profile=[a-zA-Z0-9]{1,32}$/.test(args[0]));
}
