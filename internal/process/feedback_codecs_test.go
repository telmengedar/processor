package process

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func TestFeedbackSharedCodecsNative(t *testing.T) {
	common := exampleText("artifacts/feedback-common.py")
	topic := "Topic skills: ä b c d"
	digest := Hash(topic)[:16]
	setup := fmt.Sprintf("\nTOPIC=%q\nDIGEST=%q\nREF='j.d.'+DIGEST\nIDS={'jobId':900101,'campaignId':90011,'customerId':90001}\n", topic, digest)
	cases := map[string]string{
		"unicode-identity-digest-and-reference": "assert topic_identity('skills','  Ä_B%  \\\"C\\\" \\\\ D ')==TOPIC\nassert topic_digest(TOPIC)==DIGEST\nassert fact_reference('job','demand',DIGEST)==REF\nassert len(REF.encode())==20\nassert resolve_fact_reference(REF,IDS)=='Fact Job 900101 | demand | topic '+DIGEST",
		"packed-sets":                           "refs=['c.a.'+DIGEST,REF]\nassert encode_derivations(refs)==' '.join(sorted(refs))\nassert decode_derivations(encode_derivations(refs))==tuple(sorted(refs))\np=page_set_reference('f'*64,16)\nassert len(p)<=72\nassert decode_page_set_reference(p)==('f'*64,16)\nassert decode_pending(encode_pending(refs,p))==(tuple(sorted(refs)),p)",
		"strict-reference-and-page-guards":      "bad=[lambda:decode_derivations(' '+REF),lambda:decode_derivations(REF+' '+REF),lambda:decode_derivations('x.d.'+DIGEST),lambda:decode_derivations(' '.join('j.d.'+format(i,'016x') for i in range(6))),lambda:decode_pending('t.'+'f'*8+'.1'),lambda:decode_pending('t.'+'f'*64+'.0'),lambda:decode_pending('t.'+'f'*64+'.1 t.'+'e'*64+'.2'),lambda:fact_reference([], 'd', DIGEST)]\nfor f in bad:\n try:f()\n except ValueError as e:assert str(e).startswith('format_mismatch:')\n else:raise AssertionError('malformed token accepted')",
		"fact-human-line":                       "fields={'polarity':'demand','scope':'job','category':'skills','topic':TOPIC,'extractionVersion':'feedback-extract/4'}\nrow={'type':'fact','name':resolve_fact_reference(REF,IDS),'content':content('Eine belegte Anforderung.',fields)}\nf=fact_record(row)\nassert f['statement']=='Eine belegte Anforderung.' and f['topic']==TOPIC and f['key']==row['name']\nfields['support']=1\nrow['content']=content('Eine belegte Anforderung.',fields)\ntry:fact_record(row)\nexcept ValueError:pass\nelse:raise AssertionError('legacy aggregate accepted')",
		"committed-pending-does-not-change-D":   "fields=dict(IDS,evidenceAt='2026-12-10T08:15:00Z',derivedFingerprint='a'*64,derivations=REF,pending='c.a.'+DIGEST)\nrow={'id':7,'type':'feedback','content':content('Feedback',fields)}\nr=committed_feedback_record(row)\nassert r['factKeys']==(resolve_fact_reference(REF,IDS),) and r['id']==7\nassert set(r)=={'id','jobId','campaignId','customerId','evidenceAt','factKeys'}",
		"empty-intent-withdrawn":                "row={'id':7,'type':'feedback','content':''}\nassert committed_feedback_record(row) is None\nfields=dict(IDS,derivations='',pending=REF)\nrow['content']=content('Intent',fields)\nassert committed_feedback_record(row) is None\nfields['derivedFingerprint']='withdrawn'\nrow['content']=content('Withdrawn',fields)\nassert committed_feedback_record(row) is None",
		"legacy-and-corrupt-feedback":           "base=dict(IDS,evidenceAt='2026-12-10T08:15:00Z',derivedFingerprint='a'*64,derivations=REF,pending='')\nvariants=[]\nf=dict(base);f.pop('derivations');variants.append(f)\nf=dict(base);f.pop('jobId');variants.append(f)\nf=dict(base,derivedFingerprint='pending');variants.append(f)\nf=dict(base,support=1);variants.append(f)\nf=dict(base);f.pop('derivedFingerprint');variants.append(f)\nfor fields in variants:\n try:committed_feedback_record({'id':7,'type':'feedback','content':content('Feedback',fields)})\n except ValueError as e:assert str(e).startswith('format_mismatch:')\n else:raise AssertionError('invalid committed state accepted')",
	}
	python := sandboxPython(t)
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			source := common + setup + "\ndef execute(c):\n"
			for _, line := range strings.Split(body, "\n") {
				source += " " + line + "\n"
			}
			source += " c.clear()\n return {'mode':'result','value':True}\n"
			reply, err := python.script(context.Background(), source, "execute", map[string]any{})
			if err != nil || reply.Result["value"] != true {
				t.Fatalf("native codec contract: %v", err)
			}
		})
	}
}
