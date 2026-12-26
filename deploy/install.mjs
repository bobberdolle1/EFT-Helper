// Installer for EFT Helper.
// Usage:
//   node deploy/install.mjs user@host http://LAN-IP:8765 [socks5h://host:port] [--share] [--skip-build] [--public-url https://...]
import { existsSync, mkdirSync, readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { parseEnv } from 'node:util';
import { execFileSync } from 'node:child_process';

// Resolve .env and deployment artifacts from the repository root, even outside the repo.
process.chdir(fileURLToPath(new URL('../', import.meta.url)));

const DEFAULT_NO_PROXY = 'status.escapefromtarkov.com,tarkovtracker.org,127.0.0.1,localhost';
const DEFAULT_CLOUDFLARED_IMAGE = 'cloudflare/cloudflared:2026.9.1';

const rawArgs = process.argv.slice(2);
let share = false;
let skipBuild = false;
let cliPublicUrl = '';
const positional = [];

for (let i = 0; i < rawArgs.length; i++) {
  const arg = rawArgs[i];
  if (arg === '--share') {
    share = true;
  } else if (arg === '--skip-build') {
    skipBuild = true;
  } else if (arg === '--public-url') {
    if (i + 1 >= rawArgs.length) throw Error('--public-url requires a value');
    cliPublicUrl = rawArgs[++i];
  } else if (arg.startsWith('--public-url=')) {
    cliPublicUrl = arg.slice('--public-url='.length);
  } else if (arg.startsWith('--')) {
    throw Error(`Unknown flag: ${arg}`);
  } else {
    positional.push(arg);
  }
}

const [host, address, cliProxy = ''] = positional;
if (!host || !address) {
  throw Error('Usage: node deploy/install.mjs user@host http://LAN-IP:8765 [socks5h://host:port] [--share] [--skip-build] [--public-url https://...]');
}

const listenUrl = new URL(address);
if (!/^[\w.-]+@[\w.-]+$/.test(host) || !/^http:\/\/[\d.]+:\d+$/.test(address)) {
  throw Error('Expected SSH destination (user@host) and LAN HTTP address (http://IP:PORT)');
}

const dotEnv = parseEnv(readFileSync('.env', 'utf8'));
const BOT_TOKEN = (dotEnv.BOT_TOKEN || '').trim();
const ADMIN_IDS = (dotEnv.ADMIN_IDS || '').trim();
const BOT_USERNAME = (dotEnv.BOT_USERNAME || '').trim().replace(/^@/, '');
const EFT_AI_MODEL = (dotEnv.EFT_AI_MODEL || '').trim();
const CLOUDFLARED_TUNNEL_TOKEN = (dotEnv.CLOUDFLARED_TUNNEL_TOKEN || '').trim();
const CLOUDFLARED_IMAGE = (dotEnv.CLOUDFLARED_IMAGE || DEFAULT_CLOUDFLARED_IMAGE).trim();

const proxy = (cliProxy || dotEnv.HTTPS_PROXY || '').trim();
if (proxy && !/^socks5h?:\/\/[\w.-]+:\d+$/.test(proxy)) {
  throw Error('Invalid proxy URL; expected socks5://host:port or socks5h://host:port');
}
if (!/^\d+:[\w-]+$/.test(BOT_TOKEN) || !/^\d+(,\s*\d+)*$/.test(ADMIN_IDS)) {
  throw Error('Check BOT_TOKEN and ADMIN_IDS in .env');
}
if (BOT_USERNAME && !/^[A-Za-z0-9_]{3,64}$/.test(BOT_USERNAME)) {
  throw Error('Invalid BOT_USERNAME in .env');
}
if (EFT_AI_MODEL && /[\r\n]/.test(EFT_AI_MODEL)) {
  throw Error('Invalid EFT_AI_MODEL in .env');
}
if (CLOUDFLARED_TUNNEL_TOKEN && /[\s\r\n]/.test(CLOUDFLARED_TUNNEL_TOKEN)) {
  throw Error('Invalid CLOUDFLARED_TUNNEL_TOKEN in .env');
}
if (!/^[\w./:@-]+$/.test(CLOUDFLARED_IMAGE)) {
  throw Error('Invalid CLOUDFLARED_IMAGE in .env');
}

// A server-managed connector keeps Cloudflare credentials off the build PC.
const serverPortal = execFileSync('ssh', ['-oBatchMode=yes', '-oConnectTimeout=10', host,
  `cd .config/eft-shtab 2>/dev/null || exit 0
if test -s tunnel.env; then
  echo named
  if test -f env; then sed -n 's/^PORTAL_URL=//p' env; fi
fi`], {encoding: 'utf8'}).trim().split('\n');
const serverTunnel = serverPortal[0] === 'named';
if (serverTunnel && CLOUDFLARED_TUNNEL_TOKEN) {
  throw Error('Tunnel managed on server; remove the duplicate token from local .env.');
}
const portalUrl = (cliPublicUrl || dotEnv.PORTAL_URL || serverPortal[1] || address).trim();
const parsedPortal = new URL(portalUrl);
if (!['http:', 'https:'].includes(parsedPortal.protocol) || parsedPortal.origin !== portalUrl.replace(/\/$/, '')) {
  throw Error('PORTAL_URL must be an HTTP(S) origin without credentials or a path');
}
if ((serverTunnel || CLOUDFLARED_TUNNEL_TOKEN) && parsedPortal.protocol !== 'https:') {
  throw Error('Specify --public-url https://... for a named tunnel.');
}

const mergeNoProxy = (base, extra = []) => {
  const seen = new Set();
  for (const item of [...base.split(','), ...extra]) {
    const trimmed = item.trim();
    if (trimmed) seen.add(trimmed);
  }
  return [...seen].join(',');
};

const serviceNoProxy = mergeNoProxy(dotEnv.NO_PROXY || DEFAULT_NO_PROXY, ['127.0.0.1', 'localhost']);
const shareNoProxy = mergeNoProxy(serviceNoProxy, [listenUrl.hostname]);

const run = (cmd, args, opts = {}) => execFileSync(cmd, args, { stdio: 'inherit', ...opts });

if (!skipBuild) {
  console.log('==> [1/6] Checking scripts, running go test -race ./... and go vet ./...');
  for (const script of ['web/app.js', 'web/arsenal.js', 'web/stash.js', 'web/map.js', 'web/atlas-data.js', 'deploy/install.mjs', 'deploy/edge.mjs']) {
    run(process.execPath, ['--check', script]);
  }
  run('go', ['test', '-race', './...']);
  run('go', ['vet', './...']);

  console.log('==> [2/6] Building Linux server (dist/eft-shtab) and Windows companion (dist/eft-radio.exe)...');
  mkdirSync('dist', { recursive: true });
  const baseBuildEnv = { ...process.env, CGO_ENABLED: '0', GOARCH: 'amd64', GOAMD64: 'v1' };
  run('go', ['build', '-trimpath', '-ldflags=-s -w', '-o', 'dist/eft-shtab', '.'], {
    env: { ...baseBuildEnv, GOOS: 'linux' },
  });
  run('go', ['build', '-trimpath', '-ldflags=-s -w', '-o', 'dist/eft-radio.exe', '.'], {
    env: { ...baseBuildEnv, GOOS: 'windows' },
  });
} else {
  console.log('==> [1-2/6] Skipping tests and build (--skip-build)');
  if (!existsSync('dist/eft-shtab')) {
    throw Error('dist/eft-shtab not found; run without --skip-build first');
  }
}

const ssh = (command, input) =>
  execFileSync('ssh', ['-oBatchMode=yes', '-oConnectTimeout=10', host, command], {
    input,
    stdio: ['pipe', 'inherit', 'inherit'],
  });

const envLines = [
  `BOT_TOKEN=${BOT_TOKEN}`,
  `ADMIN_IDS=${ADMIN_IDS.replaceAll(' ', '')}`,
  `EFT_LISTEN=${listenUrl.host}`,
  `PORTAL_URL=${portalUrl}`,
  `HTTPS_PROXY=${proxy}`,
  `NO_PROXY=${serviceNoProxy}`,
];
if (BOT_USERNAME) envLines.push(`BOT_USERNAME=${BOT_USERNAME}`);
if (EFT_AI_MODEL) envLines.push(`EFT_AI_MODEL=${EFT_AI_MODEL}`);

const shareEnvLines = [
  `PORTAL_URL=${address}`,
  `HTTPS_PROXY=${proxy.replace(/^socks5h:/, 'socks5:')}`,
  `NO_PROXY=${shareNoProxy}`,
  `CLOUDFLARED_IMAGE=${CLOUDFLARED_IMAGE}`,
  'CLOUDFLARED_METRICS=127.0.0.1:20241',
];
if (CLOUDFLARED_TUNNEL_TOKEN) {
  shareEnvLines.push(`CLOUDFLARED_TUNNEL_TOKEN=${CLOUDFLARED_TUNNEL_TOKEN}`);
}
const publicHealth = serverTunnel || CLOUDFLARED_TUNNEL_TOKEN ? `${parsedPortal.origin}/healthz` : '';
if (publicHealth) shareEnvLines.push(`PUBLIC_HEALTH_URL=${publicHealth}`);

console.log(`==> [3/6] Preparing remote directories, env files, and pre-deploy backup on ${host}...`);
ssh('set -eu; umask 077; mkdir -p .local/bin .config/systemd/user; install -d -m700 .config/eft-shtab .local/share/eft-shtab .local/share/eft-shtab/backup');
ssh('umask 077; cat > .config/eft-shtab/env.new && mv .config/eft-shtab/env.new .config/eft-shtab/env', `${envLines.join('\n')}\n`);
// Preserve Quick Tunnel URLs and existing cookies on application-only releases.
const updateShare = file => `set -eu; umask 077
cat > ${file}.new
if ! cmp -s ${file}.new ${file}; then touch .config/eft-shtab/restart-share; fi
mv ${file}.new ${file}`;
ssh(updateShare('.config/eft-shtab/share-env'), `${shareEnvLines.join('\n')}\n`);

// Save previous binary for automatic rollback and create a consistent pre-deploy SQLite snapshot.
ssh(`set -eu
umask 077
if [ -f .local/bin/eft-shtab ]; then
  cp -f .local/bin/eft-shtab .local/bin/eft-shtab.prev
  chmod 700 .local/bin/eft-shtab.prev
fi
DB=.local/share/eft-shtab/shtab.db
SNAP=".local/share/eft-shtab/backup/pre-deploy-$(date -u +%Y%m%d-%H%M%SZ).db"
if [ -f "$DB" ]; then
  if command -v sqlite3 >/dev/null 2>&1; then
    sqlite3 "$DB" ".timeout 5000" "VACUUM INTO '$SNAP';"
  elif command -v python3 >/dev/null 2>&1; then
    python3 - "$DB" "$SNAP" <<'PY'
import sqlite3, sys
src = sqlite3.connect(sys.argv[1], timeout=5)
dst = sqlite3.connect(sys.argv[2])
try:
    src.backup(dst)
finally:
    dst.close()
    src.close()
PY
  else
    echo "Install sqlite3 or python3 to back up the live WAL database." >&2
    exit 1
  fi
  chmod 600 "$SNAP"
  echo "Pre-deploy DB snapshot saved: $SNAP"
fi
`);

console.log('==> [4/6] Uploading binary, systemd units, and tunnel wrapper...');
run('scp', ['-q', '-oBatchMode=yes', 'dist/eft-shtab', `${host}:.local/bin/eft-shtab.new`]);
ssh('umask 022; tr -d "\\r" > .config/systemd/user/eft-shtab.service.new && mv .config/systemd/user/eft-shtab.service.new .config/systemd/user/eft-shtab.service', readFileSync('deploy/eft-shtab.service'));
ssh(updateShare('.config/systemd/user/eft-share.service'), readFileSync('deploy/eft-share.service', 'utf8').replaceAll('\r', ''));
ssh(updateShare('.local/bin/eft-share') + '\nchmod 700 .local/bin/eft-share', readFileSync('deploy/eft-share', 'utf8').replaceAll('\r', ''));
ssh('set -eu; umask 077; cat > .local/bin/eft-gemini.new; chmod 700 .local/bin/eft-gemini.new; mv .local/bin/eft-gemini.new .local/bin/eft-gemini',
    readFileSync('deploy/eft-gemini', 'utf8').replaceAll('\r', ''));

console.log('==> [5/6] Activating release and polling /healthz (with automatic rollback)...');
const healthUrlLan = `http://${listenUrl.host}/healthz`;
const shareEnabled = share || serverTunnel || Boolean(CLOUDFLARED_TUNNEL_TOKEN);

ssh(`set -eu
chmod 700 .local/bin/eft-shtab.new
mv .local/bin/eft-shtab.new .local/bin/eft-shtab
systemctl --user daemon-reload
systemctl --user enable eft-shtab

if command -v loginctl >/dev/null 2>&1; then
  LINGER=$(loginctl show-user "$USER" -p Linger --value 2>/dev/null || true)
  if [ "$LINGER" != "yes" ]; then
    echo "WARNING: systemd user linger is '$LINGER' (not 'yes'). Service may stop after SSH logout. Run: sudo loginctl enable-linger $USER" >&2
  fi
fi

OK=0
if systemctl --user restart eft-shtab; then
  for i in $(seq 1 15); do
    if systemctl --user is-active --quiet eft-shtab && curl -fsS -m 2 '${healthUrlLan}' >/dev/null 2>&1; then
      OK=1
      break
    fi
    sleep 1
  done
fi

if [ "$OK" -ne 1 ]; then
  echo "ERROR: eft-shtab failed /healthz check within 15s!" >&2
  journalctl --user -u eft-shtab.service --no-pager -n 40 >&2 || true
  if [ -f .local/bin/eft-shtab.prev ]; then
    echo "Rolling back to .local/bin/eft-shtab.prev..." >&2
    cp -p .local/bin/eft-shtab.prev .local/bin/eft-shtab.new
    mv .local/bin/eft-shtab.new .local/bin/eft-shtab
    systemctl --user restart eft-shtab || true
  fi
  exit 1
fi

echo "Health check passed."
${shareEnabled ? `systemctl --user enable eft-share
if [ -e .config/eft-shtab/restart-share ] || { [ -s .config/eft-shtab/tunnel.env ] && [ -f .local/share/eft-shtab/public-url ]; }; then
  systemctl --user restart eft-share
  rm -f .config/eft-shtab/restart-share
else
  systemctl --user start eft-share
fi` : 'systemctl --user disable --now eft-share'}
`);

if (publicHealth) {
  console.log('==> Checking the public HTTPS path through the named tunnel...');
  ssh(`set -eu
read -r proxy
read -r url
# systemd starts the wrapper before cloudflared registers its first connection.
# The Worker sends Retry-After: 60 while the route is down.
curl -fs --noproxy '*' --max-time 2 --retry 20 --retry-delay 1 --retry-all-errors --retry-max-time 30 \
  -o /dev/null http://127.0.0.1:20241/ready || { echo 'Cloudflare connector did not register.' >&2; exit 1; }
curl -fsS --proxy "$proxy" --max-time 8 --retry 2 --retry-max-time 75 "$url" |
  grep -Fqx '{"ok":true}' || { echo 'Public health failed. Check eft-share and the Cloudflare route.' >&2; exit 1; }`,
    `${proxy.replace(/^socks5:/, 'socks5h:')}\n${publicHealth}\n`);
}

console.log('==> [6/6] Deploy complete.');
