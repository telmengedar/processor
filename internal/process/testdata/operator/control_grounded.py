def execute(c):
    c.route = 'finish'
    c.outcome = 'failed'
    c.answer = c.get('answer', '')
    c.evidence = c.get('evidence', {})
    c.execution = c.get('execution', 0)
    c.explanation = ''
    c.descriptorId = c.get('descriptorId', 0)
    c.generated = c.get('generated', False)
    c.attempt = c.get('attempt', 0)
    c.proposal = {}
    stage = c.stage
    value = c.value
    if stage == 'retry':
        c.route = 'generate'
    elif stage == 'choice':
        decision = value.get('decision')
        if decision == 'reuse':
            c.descriptorId = value['descriptorId']
            c.route = 'call'
        elif decision == 'generate':
            c.generated = True
            c.route = 'generate'
        elif decision == 'needs_input' and value.get('question', '').strip():
            c.outcome = 'needs_input'
            c.explanation = value['question']
            c.route = 'ask'
        else:
            raise ValueError('invalid chooser submission')
    elif stage == 'generation':
        c.attempt += 1
        if value.get('ok') and value['value'].get('status') == 'completed':
            c.proposal = value['value']['output']['proposal']
            c.route = 'publish'
        else:
            c.explanation = 'The generator did not produce a valid proposal.'
            if c.attempt < 2:
                c.route = 'generate'
    elif stage == 'publication':
        if value.get('ok'):
            observed = value['value']
            if observed.get('outcome') == 'published':
                c.descriptorId = observed['capability']['descriptorId']
                c.route = 'call'
            elif observed.get('outcome') in ('missing_capability', 'needs_authority', 'needs_input'):
                c.outcome = observed['outcome']
                c.explanation = observed['explanation']
                if c.outcome == 'needs_input': c.route = 'ask'
            else:
                raise ValueError('unknown publication receipt')
        else:
            c.explanation = 'The proposal did not pass publication admission.'
            if c.attempt < 2:
                c.route = 'generate'
    elif stage == 'call':
        if value.get('ok') and value['value'].get('outcome') == 'needs_input':
            c.outcome = 'needs_input'
            c.explanation = value['value']['explanation']
            c.route = 'ask'
        elif value.get('ok') and value['value'].get('status') == 'completed':
            c.answer = value['value']['output'].get('answer', '')
            c.evidence = value['value']['evidence']
            c.execution = c.evidence['execution']
            if not isinstance(c.answer, str) or not c.answer.strip():
                c.explanation = 'The workflow did not produce a nonblank answer.'
                if c.generated and c.attempt < 2:
                    c.route = 'generate'
            else:
                c.route = 'assess'
        else:
            c.explanation = 'The selected workflow failed during execution.'
            if c.generated and c.attempt < 2:
                c.route = 'generate'
    elif stage == 'assessment':
        if value.get('accepted') is True:
            c.outcome = 'answered'
        elif value.get('accepted') is False:
            c.explanation = value.get('explanation', 'The generated answer did not satisfy the task.')
            if c.execution < 2 and c.attempt < 2:
                c.route = 'reject'
        else:
            raise ValueError('assessment must submit a boolean')
    elif stage == 'rejection':
        c.answer = ''
        c.evidence = {}
        if c.execution < 2 and c.attempt < 2:
            c.generated = True
            c.route = 'generate'
    else:
        raise ValueError('unknown operator stage')
    return {'mode': 'result', 'value': None}


def traversal(c):
    return c.route
