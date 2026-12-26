// node deploy/install.mjs user@host http://LAN-IP:8765 [socks5h://host:port] [--share]
import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { parseEnv } from 'node:util';
import { execFileSync } from 'node:child_process';
// Resolve .env and both deployment bundles from the same checkout, even outside the repo.
process.chdir(fileURLToPath(new URL('../', import.meta.url)));
const share = process.argv.includes('--share');
const [host, address, proxy = ''] = process.argv.slice(2).filter(v => v !== '--share');
const url = new URL(address);
if (!/^[\w.-]+@[\w.-]+$/.test(host) || !/^http:\/\/[\d.]+:\d+$/.test(address) || (proxy && !/^socks5h?:\/\/[\w.-]+:\d+$/.test(proxy))) throw Error('Expected SSH destination, LAN HTTP address, optional SOCKS server');
const { BOT_TOKEN, ADMIN_IDS } = parseEnv(readFileSync('.env','utf8'));
if (!/^\d+:[\w-]+$/.test(BOT_TOKEN) || !/^\d+(,\s*\d+)*$/.test(ADMIN_IDS)) throw Error('Check BOT_TOKEN and ADMIN_IDS in .env');
const ssh = (command, input) => execFileSync('ssh',['-oBatchMode=yes',host,command],{input,stdio:['pipe','inherit','inherit']});
ssh('set -eu; umask 077; mkdir -p .local/bin .config/systemd/user; install -d -m700 .config/eft-shtab .local/share/eft-shtab');
ssh('umask 077; cat > .config/eft-shtab/env.new && mv .config/eft-shtab/env.new .config/eft-shtab/env',`BOT_TOKEN=${BOT_TOKEN}\nADMIN_IDS=${ADMIN_IDS.replaceAll(' ','')}\nEFT_LISTEN=${url.host}\nPORTAL_URL=${address}\nHTTPS_PROXY=${proxy}\nNO_PROXY=localhost,127.0.0.1\n`);
ssh('umask 077; cat > .config/eft-shtab/share-env',`PORTAL_URL=${address}\nHTTPS_PROXY=${proxy.replace('socks5h:', 'socks5:')}\nNO_PROXY=localhost,127.0.0.1,${url.hostname}\n`);
execFileSync('scp',['-q','-oBatchMode=yes','dist/eft-shtab',host+':.local/bin/eft-shtab.new'],{stdio:'inherit'});
execFileSync('scp',['-q','-oBatchMode=yes','deploy/eft-shtab.service','deploy/eft-share.service',host+':.config/systemd/user/'],{stdio:'inherit'});
ssh('umask 077; tr -d "\\r" > .local/bin/eft-share && chmod 700 .local/bin/eft-share',readFileSync('deploy/eft-share'));
ssh(`set -eu
chmod 700 .local/bin/eft-shtab.new
mv .local/bin/eft-shtab.new .local/bin/eft-shtab
systemctl --user daemon-reload
systemctl --user enable eft-shtab
systemctl --user restart eft-shtab
systemctl --user ${share ? 'enable' : 'disable'} --now eft-share
`);
