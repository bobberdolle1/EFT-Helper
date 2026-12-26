"""Local, serialized PTT requests. Audio never leaves memory."""

import io
import json
import os
import re
import socket
import socketserver
import wave
from http.server import BaseHTTPRequestHandler

from cffi import FFI

# Use the native libraries directly: neither microphone nor playback clients.
ffi = FFI()
ffi.cdef("""
    void vosk_set_log_level(int);
    void *vosk_model_new(const char *);
    void *vosk_recognizer_new_grm(void *, float, const char *);
    void *vosk_recognizer_new(void *, float);
    void vosk_recognizer_set_words(void *, int);
    const char *vosk_recognizer_result(void *);
    int vosk_recognizer_accept_waveform(void *, const char *, int);
    const char *vosk_recognizer_final_result(void *);
    void vosk_recognizer_free(void *);

    typedef struct {
        const char *data_path, *config_path;
        const char **resource_paths;
        int (*set_sample_rate)(int, void *);
        int (*play_speech)(const short *, unsigned int, void *);
        void *unused_callbacks[7];
        unsigned int options;
    } RHVoice_init_params;
    typedef struct {
        const char *voice_profile;
        double absolute_rate, absolute_pitch, absolute_volume;
        double relative_rate, relative_pitch, relative_volume;
        int punctuation_mode;
        const char *punctuation_list;
        int capitals_mode, flags;
    } RHVoice_synth_params;
    void *RHVoice_new_tts_engine(const RHVoice_init_params *);
    void *RHVoice_new_message(void *, const char *, unsigned int, int,
                              const RHVoice_synth_params *, void *);
    int RHVoice_speak(void *);
    void RHVoice_delete_message(void *);
""")
vosk = ffi.dlopen('./vosk/libvosk.so')
voice = ffi.dlopen('libRHVoice.so.5')


COMMANDS = (
    'куда идти дальше', 'какой выход', 'план б', 'план бэ', 'что собрать',
    'кому что нужно', 'что искать', 'какие ключи', 'у кого ключи',
    'кто жив', 'итоги рейда', 'разбор рейда', 'маршрут', 'следующая точка',
    'какие задания', 'план', 'цели', 'кто в отряде', 'квесты', 'лут',
)
grammar = json.dumps([*COMMANDS, *('штаб ' + cmd for cmd in COMMANDS), '[unk]'],
                     ensure_ascii=False).encode()


def transcribe(pcm):
    """Free speech on the same local model; preserve both sides of a pause."""
    if not any(pcm):
        return ''
    decoder = vosk.vosk_recognizer_new(model, 16000)
    if not decoder:
        raise RuntimeError('decoder')
    try:
        vosk.vosk_recognizer_set_words(decoder, 1)
        words = []
        for pos in range(0, len(pcm), 8000):
            chunk = pcm[pos:pos + 8000]
            status = vosk.vosk_recognizer_accept_waveform(decoder, chunk, len(chunk))
            if status < 0:
                raise RuntimeError('waveform')
            if status:
                result = ffi.string(vosk.vosk_recognizer_result(decoder))
                words.extend(json.loads(result).get('result', []))
        result = ffi.string(vosk.vosk_recognizer_final_result(decoder))
        words.extend(json.loads(result).get('result', []))
        if not words or sum(w['conf'] for w in words) < 0.5 * len(words):
            return ''
        return ' '.join(w['word'] for w in words)
    finally:
        vosk.vosk_recognizer_free(decoder)


def recognize(pcm):
    if pcm.count(0) == len(pcm):
        return ''
    # A new decoder discards the previous player's audio and speaker adaptation.
    decoder = vosk.vosk_recognizer_new_grm(model, 16000, grammar)
    if not decoder:
        raise RuntimeError('decoder')
    try:
        if vosk.vosk_recognizer_accept_waveform(decoder, pcm, len(pcm)) < 0:
            raise RuntimeError('waveform')
        result = ffi.string(vosk.vosk_recognizer_final_result(decoder))
        text = json.loads(result)['text']
        if text.removeprefix('штаб ') not in COMMANDS:
            return ''
        return text.replace('план бэ', 'план б')
    finally:
        vosk.vosk_recognizer_free(decoder)


@ffi.callback('int(int, void *)')
def sample_rate(rate, context):
    wav = ffi.from_handle(context)
    if wav.getnframes():
        return int(rate == wav.getframerate())
    wav.setframerate(rate)
    return 1


@ffi.callback('int(const short *, unsigned int, void *)')
def samples(data, count, context):
    wav = ffi.from_handle(context)
    wav.writeframesraw(ffi.buffer(data, count * 2))
    return int(wav.getnframes() < 90 * wav.getframerate())


def speak(text):
    # RHVoice treats a standalone Russian «б» as a particle, not a letter.
    text = re.sub(r'\b(план\s+)[бb]\b', r'\1бэ', text, flags=re.I).encode()
    audio = io.BytesIO()
    with wave.open(audio, 'wb') as wav:
        wav.setparams((1, 2, 16000, 0, 'NONE', 'not compressed'))
        handle = ffi.new_handle(wav)
        msg = voice.RHVoice_new_message(engine, text, len(text), 0, params, handle)
        if not msg:
            raise RuntimeError('message')
        try:
            if not voice.RHVoice_speak(msg) or not 0 < wav.getnframes() < 90 * wav.getframerate():
                raise RuntimeError('speech')
        finally:
            voice.RHVoice_delete_message(msg)
    return audio.getvalue()


class Handler(BaseHTTPRequestHandler):
    timeout = 3

    def log_message(self, *args):
        pass

    def reply(self, status, body=b'', mime='application/json'):
        self.send_response(status)
        self.send_header('Content-Type', mime)
        self.send_header('Content-Length', str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_POST(self):
        if self.path not in ('/recognize', '/transcribe', '/speak'):
            return self.reply(404)
        lengths = self.headers.get_all('Content-Length', [])
        if 'Transfer-Encoding' in self.headers or len(lengths) != 1:
            return self.reply(400)
        size = lengths[0]
        if not size.isascii() or not size.isdigit() or len(size) > 9:
            return self.reply(400)
        size = int(size)
        pcm = self.path != '/speak'
        seconds = 18 if self.path == '/transcribe' else 6
        if size > (seconds * 16000 * 2 if pcm else 500 * 4):
            return self.reply(413)
        if not size or (pcm and size % 2):
            return self.reply(400)
        body = self.rfile.read(size)
        if len(body) != size:
            return self.reply(400)
        if pcm:
            try:
                result = transcribe(body) if self.path == '/transcribe' else recognize(body)
            except RuntimeError:
                return self.reply(500)
            return self.reply(200, json.dumps({'text': result}, ensure_ascii=False).encode())
        try:
            text = body.decode('utf-8')
        except UnicodeDecodeError:
            return self.reply(400)
        if len(text) > 500:
            return self.reply(413)
        if not text.strip() or '\x00' in text:
            return self.reply(400)
        try:
            audio = speak(text)
        except RuntimeError:
            return self.reply(422)
        return self.reply(200, audio, 'audio/wav')


if __name__ == '__main__':
    vosk.vosk_set_log_level(-1)
    model = vosk.vosk_model_new(b'vosk-model-small-ru-0.22')
    data = ffi.new('char[]', os.fsencode(os.path.abspath('usr/share/RHVoice')))
    init = ffi.new('RHVoice_init_params *', dict(data_path=data, config_path=data,
                   set_sample_rate=sample_rate, play_speech=samples))
    engine = voice.RHVoice_new_tts_engine(init)
    if not model or not engine:
        raise RuntimeError('speech engine initialization')
    profile = ffi.new('char[]', b'Anna')
    params = ffi.new('RHVoice_synth_params *', dict(voice_profile=profile,
                     relative_rate=1, relative_pitch=1, relative_volume=1))
    speak('Штаб')  # Load only the selected voice before reporting readiness.
    with socketserver.UnixStreamServer('../voice.sock', Handler) as server:
        os.chmod('../voice.sock', 0o600)
        if 'NOTIFY_SOCKET' in os.environ:
            with socket.socket(socket.AF_UNIX, socket.SOCK_DGRAM) as notify:
                notify.sendto(b'READY=1', os.environ['NOTIFY_SOCKET'])
        server.serve_forever(poll_interval=None)
