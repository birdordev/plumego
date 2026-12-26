import { readFileSync } from 'node:fs';
import { execFileSync } from 'node:child_process';
import { MODULE_FACTS } from '../generated/modules';
import { ROUTING_SCENARIOS } from '../generated/routing';

const read = (path: string) => readFileSync('../' + path, 'utf8');
const revision = process.env.GITHUB_SHA || process.env.CF_PAGES_COMMIT_SHA ||
  execFileSync('git', ['rev-parse', 'HEAD'], { encoding: 'utf8' }).trim();
if (!/^[a-f0-9]{40}$/.test(revision)) throw Error('Invalid source revision');
const pin = read('cmd/plumego/go.mod').match(/^\s*github\.com\/birdordev\/plumego (v\S+)$/m)?.[1];
if (!pin) throw Error('Missing scaffold framework version');
const repo = 'https://github.com/birdordev/plumego/tree/' + revision + '/';
const guide = read('website/src/content/docs/docs/first-delivery.mdx').replace(/^---\r?\n[\s\S]*?\r?\n---\s*/, '');
if (!guide.startsWith('## ') || !guide.includes('plumego agents validate-diff')) throw Error('Invalid first delivery guide');

export const intro = '# Plumego\n\n> Build and maintain Go HTTP services with coding agents.\n\n' +
  'Source revision ' + revision + '. Generated projects default to ' + pin +
  '. Check the application go.mod before using APIs from this source tree.\n';
export const quickstart = intro + '\n' + guide;
export const recipes = ROUTING_SCENARIOS.en.map(task =>
  '## ' + task.chipLabel + '\n\n' + task.intent + '\n\nRead first\n\n' +
  task.startWith.map(path => '- [' + path + '](' + repo + path + ')').join('\n')
).join('\n\n');
export function apiIndex() {
  const symbols = MODULE_FACTS.stableRoots.flatMap(root => {
    const snapshot = read('docs/baselines/stable-api/snapshots/' + root + '-head.snapshot');
    const entries = snapshot.split(/\r?\n/).filter(line => line.startsWith('symbol\t')).map(line => {
      const [, pkg, kind, name] = line.split('\t');
      if (!pkg?.startsWith('github.com/birdordev/plumego/' + root) || !name || !kind) {
        throw Error('Invalid snapshot entry for ' + root);
      }
      return { package: pkg, kind, name };
    });
    if (!entries.length) throw Error('Empty snapshot for ' + root);
    return entries;
  });
  return { revision, scaffoldFramework: pin, scope: 'stable root snapshots at source revision', symbols };
}
