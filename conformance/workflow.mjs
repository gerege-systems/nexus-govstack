#!/usr/bin/env node
// Makes the process and the instance that GovStack's tests take to be there, in
// a block on WORKFLOW with the key in CONFORMANCE_KEY. It goes by GovStack's own
// API, with BPMN as any other tool writes it.
const at = process.env.WORKFLOW ?? 'http://localhost:3334';

async function call(path, body) {
  const headers = { Authorization: `Bearer ${process.env.CONFORMANCE_KEY}`, 'Content-Type': 'application/json' };
  const res = await fetch(at + path, { method: 'POST', headers, body: JSON.stringify(body) });
  if (!res.ok) throw new Error(`${path} answered ${res.status}: ${await res.text()}`);
  return res.json();
}

const value = `<?xml version="1.0" encoding="UTF-8"?>
<definitions xmlns="http://www.omg.org/spec/BPMN/20100524/MODEL" targetNamespace="http://example.org/permits">
  <process id="permit" isExecutable="true">
    <startEvent id="asked"/>
    <sequenceFlow id="a" sourceRef="asked" targetRef="look"/>
    <userTask id="look" name="Look at it"/>
    <sequenceFlow id="b" sourceRef="look" targetRef="done"/>
    <endEvent id="done"/>
  </process>
</definitions>`;
const { id } = await call('/processes', { name: 'Building permit', type: 'Public', processBody: [{ code: 'bpmn', value }] });
await call(`/processes/${id}/start`, { processStartedBy: 'somebody', InstanceValues: [{ code: 'applicant', value: 'Somebody' }] });
