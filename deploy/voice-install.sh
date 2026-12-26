#!/bin/sh
# Ubuntu 24.04 amd64: python3 + cffi, libsonic0, curl, unzip, dpkg-deb.
# Copy deploy/voice* together; run sh voice-install.sh as the service user.
set -eu
umask 077
src=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
root=$HOME/.local/share/eft-shtab/voice
unit=$HOME/.config/systemd/user/eft-voice.service
/usr/bin/python3 -I -c 'import cffi'
mkdir -p "$root/download" "$(dirname "$unit")"
cd "$root"

fetch() {
    file=download/${1##*/}
    if ! echo "$2  $file" | sha256sum --status -c -; then
        curl -fLsS --connect-timeout 8 --max-time 300 -o "$file.part" "$1" ||
            curl -fLsS --connect-timeout 8 --max-time 300 -x socks5h://127.0.0.1:10808 -o "$file.part" "$1"
        echo "$2  $file.part" | sha256sum -c -
        mv "$file.part" "$file"
    fi
}

fetch https://alphacephei.com/vosk/models/vosk-model-small-ru-0.22.zip 961d5ff98a17f4aa6de69864d0aa71fa5bac682301d2b5d17a3f24c5c99a46d4
model=$file
fetch https://files.pythonhosted.org/packages/fc/ca/83398cfcd557360a3d7b2d732aee1c5f6999f68618d1645f38d53e14c9ff/vosk-0.3.45-py3-none-manylinux_2_12_x86_64.manylinux2010_x86_64.whl 25e025093c4399d7278f543568ed8cc5460ac3a4bf48c23673ace1e25d26619f
wheel=$file
rh=https://archive.ubuntu.com/ubuntu/pool/multiverse/r/rhvoice
fetch "$rh/librhvoice-core7_1.8.0+dfsg-3build3_amd64.deb" 1783f34c5ee495dfe58fd0bfe357b0082e840d1a4e78287afdd8c4875b95535e
core=$file
fetch "$rh/librhvoice5_1.8.0+dfsg-3build3_amd64.deb" cdcbce593b0dff3a7a8a70d43cc9f579bf67874933f808aaae677245dc568522
lib=$file
fetch "$rh/rhvoice-russian_1.8.0+dfsg-3build3_all.deb" 5fb327b95578bf01a4a47ba585b27de4e063284228597fb08fe4eae5749ceaaf
russian=$file

if [ -f "$unit" ]; then systemctl --user stop eft-voice.service; fi
unzip -oq "$model"
unzip -oq "$wheel" vosk/libvosk.so
for package in "$core" "$lib" "$russian"; do dpkg-deb -x "$package" .; done
install -m 600 "$src/voice.py" "$root/voice.py"
install -m 600 "$src/voice.service" "$unit"
systemctl --user daemon-reload
systemctl --user enable --now eft-voice.service
