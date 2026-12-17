import datetime
import hashlib
import json
import unicodedata


def normalise(value):
    value = unicodedata.normalize('NFC', str(value or '')).strip().lower()
    return ' '.join(value.replace(' — ', ' ').replace('%', ' ').replace('_', ' ').replace(chr(34), ' ').replace(chr(92), ' ').split())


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
    if not text:
        return result
    if '\nFields\n' not in text:
        raise ValueError('stored content has no Fields section')
    for line in text.split('\nFields\n', 1)[1].splitlines():
        if ': ' not in line:
            raise ValueError('invalid stored field line')
        key, value = line.split(': ', 1)
        if key in result:
            raise ValueError('duplicate stored field')
        result[key] = json.loads(value)
    return result


def utc_time(value):
    if not isinstance(value, str) or not value.endswith('Z'):
        raise ValueError('timestamps must be UTC')
    return datetime.datetime.fromisoformat(value[:-1] + '+00:00')
