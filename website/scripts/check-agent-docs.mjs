import assert from 'node:assert/strict';
import { readRepoFile } from './_shared.mjs';

const artifact = name => readRepoFile('website/dist/' + name);
const index = JSON.parse(await artifact('agents/api-index.json'));
const summary = await artifact('llms.txt');
const guide = await artifact('agents/quickstart.md');
const full = await artifact('llms-full.txt');
assert.ok(summary.includes(index.revision) && guide.includes(index.revision));
assert.ok(guide.includes(index.scaffoldFramework) && full.startsWith(guide));
assert.ok(full.includes('docs/modules/x/ai/README.md'));
for (const path of ['agents/api-index.json', 'agents/quickstart.md', 'llms-full.txt']) {
  assert.ok(summary.includes('/' + path + ')'), 'Missing resource link for ' + path);
}
const roots = new Set(index.symbols.map(item => item.package.split('/')[3]));
assert.equal(roots.size, 9);
assert.ok(index.symbols.some(item => item.package === 'github.com/birdordev/plumego/core' && item.name === 'New' && item.kind === 'func'));
console.log('Verified agent docs and ' + index.symbols.length + ' stable API entries.');
