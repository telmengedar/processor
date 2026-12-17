import datetime
import hashlib
import json
import re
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
    parsed = datetime.datetime.fromisoformat(value[:-1] + '+00:00')
    parsed = parsed.replace(tzinfo=datetime.timezone.utc) if parsed.tzinfo is None else parsed.astimezone(datetime.timezone.utc)
    fraction = re.search(r'[.,]([0-9]+)Z$', value)
    return parsed.replace(microsecond=0), fraction.group(1).rstrip('0') if fraction else ''


FEEDBACK_CATEGORIES = ('experience', 'languages', 'certificates', 'education', 'location', 'tasks', 'skills', 'other')
_FACT_LEVELS = {'j': ('job', 'Job', 'jobId'), 'k': ('campaign', 'Campaign', 'campaignId'), 'c': ('customer', 'Customer', 'customerId')}
_FACT_POLARITIES = {'d': 'demand', 'p': 'preference', 'a': 'acceptance'}


def _codec_failure(field):
    raise ValueError('format_mismatch: ' + field)


def topic_identity(category, subject):
    if category not in FEEDBACK_CATEGORIES or not isinstance(subject, str) or not normalise(subject):
        _codec_failure('topic identity')
    return 'Topic ' + category + ': ' + normalise(subject)


def topic_digest(topic_key):
    if not isinstance(topic_key, str) or not topic_key.startswith('Topic ') or ': ' not in topic_key:
        _codec_failure('topic key')
    category, subject = topic_key[6:].split(': ', 1)
    if topic_identity(category, subject) != topic_key:
        _codec_failure('noncanonical topic key')
    return hashlib.sha256(topic_key.encode('utf-8')).hexdigest()[:16]


def fact_reference(level, polarity, digest):
    if not isinstance(level, str) or not isinstance(polarity, str):
        _codec_failure('fact reference')
    levels = {value[0]: key for key, value in _FACT_LEVELS.items()}
    polarities = {value: key for key, value in _FACT_POLARITIES.items()}
    level = levels.get(level, level)
    polarity = polarities.get(polarity, polarity)
    if level not in _FACT_LEVELS or polarity not in _FACT_POLARITIES or not isinstance(digest, str) or re.fullmatch('[0-9a-f]{16}', digest) is None:
        _codec_failure('fact reference')
    return level + '.' + polarity + '.' + digest


def _fact_token(token):
    if not isinstance(token, str) or re.fullmatch('[jkc]\\.[dpa]\\.[0-9a-f]{16}', token) is None:
        _codec_failure('fact reference')
    return token


def resolve_fact_reference(reference, feedback):
    _fact_token(reference)
    level, polarity, digest = reference.split('.')
    field = _FACT_LEVELS[level][2]
    identity = feedback.get(field)
    if type(identity) is not int or identity <= 0:
        _codec_failure('scope identity')
    return 'Fact ' + _FACT_LEVELS[level][1] + ' ' + str(identity) + ' | ' + _FACT_POLARITIES[polarity] + ' | topic ' + digest


def _packed_tokens(value):
    if not isinstance(value, str) or value != value.strip() or '  ' in value or any(char.isspace() and char != ' ' for char in value):
        _codec_failure('packed references')
    tokens = value.split(' ') if value else []
    if len(tokens) != len(set(tokens)):
        _codec_failure('duplicate references')
    return tokens


def encode_derivations(refs):
    tokens = list(refs)
    if len(tokens) > 5 or len(tokens) != len(set(tokens)):
        _codec_failure('derivation count')
    return ' '.join(sorted(_fact_token(token) for token in tokens))


def decode_derivations(value):
    tokens = _packed_tokens(value)
    if len(tokens) > 5:
        _codec_failure('derivation count')
    return tuple(sorted(_fact_token(token) for token in tokens))


def page_set_reference(fingerprint_value, count):
    if not isinstance(fingerprint_value, str) or re.fullmatch('[0-9a-f]{64}', fingerprint_value) is None or type(count) is not int or not 1 <= count <= 16:
        _codec_failure('page set')
    return 't.' + fingerprint_value + '.' + str(count)


def decode_page_set_reference(value):
    if not isinstance(value, str):
        _codec_failure('page set')
    match = re.fullmatch('t\\.([0-9a-f]{64})\\.([1-9]|1[0-6])', value)
    if match is None:
        _codec_failure('page set')
    return match.group(1), int(match.group(2))


def encode_pending(refs, pageSet=None):
    packed = encode_derivations(refs)
    if pageSet is None:
        return packed
    decode_page_set_reference(pageSet)
    return packed + (' ' if packed else '') + pageSet


def decode_pending(value):
    tokens = _packed_tokens(value)
    facts = [token for token in tokens if not token.startswith('t.')]
    pages = [token for token in tokens if token.startswith('t.')]
    if len(pages) > 1:
        _codec_failure('page set count')
    if pages:
        decode_page_set_reference(pages[0])
    return decode_derivations(' '.join(facts)), pages[0] if pages else None


def fact_record(row):
    if not isinstance(row, dict) or row.get('type') != 'fact' or not isinstance(row.get('content'), str) or not isinstance(row.get('name'), str):
        _codec_failure('fact row')
    body = row['content']
    try:
        fields = parse_fields(body)
        statement = body.split('\nFields\n', 1)[0].strip()
        if set(fields) != {'polarity', 'scope', 'category', 'topic', 'extractionVersion'} or not statement or len(statement) > 500:
            _codec_failure('fact content')
        digest = topic_digest(fields['topic'])
        category = fields['topic'][6:].split(': ', 1)[0]
        if fields['category'] != category or not isinstance(fields['extractionVersion'], str) or not fields['extractionVersion']:
            _codec_failure('fact content')
        match = re.fullmatch('Fact (Job|Campaign|Customer) ([1-9][0-9]*) \\| (demand|preference|acceptance) \\| topic ([0-9a-f]{16})', row['name'])
        if match is None or match.group(4) != digest or fields['scope'] != {'Job':'job','Campaign':'campaign','Customer':'customer'}[match.group(1)] or fields['polarity'] != match.group(3):
            _codec_failure('fact identity')
    except (ValueError, KeyError, TypeError):
        _codec_failure('fact content or identity')
    return dict(fields, key=row['name'], statement=statement)


def committed_feedback_record(row):
    if not isinstance(row, dict) or row.get('type') != 'feedback' or type(row.get('id')) is not int or row['id'] <= 0 or not isinstance(row.get('content'), str):
        _codec_failure('feedback row')
    if row['content'] == '':
        return None
    try:
        fields = parse_fields(row['content'])
        if {'support','evidence','evidenceListed','latestEvidenceAt','pendingOld'} & set(fields):
            _codec_failure('legacy feedback')
        for name in ['jobId','campaignId','customerId']:
            if type(fields.get(name)) is not int or fields[name] <= 0:
                _codec_failure('feedback scope')
        refs = decode_derivations(fields['derivations'])
        decode_pending(fields['pending'])
        fp = fields.get('derivedFingerprint')
        if fp is None:
            if refs:
                _codec_failure('uncommitted derivations')
            return None
        if fp == 'withdrawn' and not refs:
            return None
        if not isinstance(fp, str) or re.fullmatch('[0-9a-f]{64}', fp) is None:
            _codec_failure('feedback fingerprint')
        utc_time(fields['evidenceAt'])
        keys = tuple(resolve_fact_reference(ref, fields) for ref in refs)
    except (ValueError, KeyError, TypeError):
        _codec_failure('feedback content or identity')
    return {name: fields[name] for name in ['jobId','campaignId','customerId','evidenceAt']} | {'id':row['id'], 'factKeys':keys}
