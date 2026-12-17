import hashlib
import json
import unicodedata


def normalise(value):
    value = unicodedata.normalize('NFC', str(value)).strip().lower()
    return ' '.join(value.replace(' — ', ' ').replace('%', ' ').replace('_', ' ').split())


def compact(value):
    return json.dumps(value, ensure_ascii=False, sort_keys=True, separators=(',', ':'))


def fingerprint(value):
    return hashlib.sha256(compact(value).encode()).hexdigest()


def canonical_state(value, reference):
    key = normalise(value)
    return reference.get('stateAliases', {}).get(key, key)


def content(title, fields):
    return title + '\n\nFields\n' + '\n'.join(k + ': ' + compact(v) for k, v in fields.items())


def parse_fields(text):
    result = {}
    for line in text.split('\nFields\n', 1)[-1].splitlines():
        if ': ' in line:
            key, value = line.split(': ', 1)
            result[key] = json.loads(value)
    return result
