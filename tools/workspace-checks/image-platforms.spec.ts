import { createProjectGraphAsync, workspaceRoot } from '@nx/devkit';
import { readFileSync } from 'node:fs';
import { join } from 'node:path';

/**
 * A Go program compiled on the runner is amd64 only. A Dockerfile that merely
 * copies it in still "builds" for any platform, publishing an image that cannot
 * start there. Another platform needs a Dockerfile that compiles the program
 * itself or picks it by TARGETARCH.
 */
const BUILDS_PER_ARCHITECTURE = /\bTARGETARCH\b|^RUN\s.*\bgo build\b/m;

describe('published images run on every platform they claim', () => {
  it('publishes a prebuilt Go program for linux/amd64 only', async () => {
    const graph = await createProjectGraphAsync({ exitOnError: false });

    const checked: string[] = [];
    const offenders: string[] = [];

    for (const [projectName, node] of Object.entries(graph.nodes)) {
      const targets = node.data.targets ?? {};
      if (targets['build']?.executor !== '@nx-go/nx-go:build') continue;

      for (const [targetName, target] of Object.entries(targets)) {
        const commands: string[] = [
          target.command,
          target.options?.command,
          ...(target.options?.commands ?? []),
        ]
          .map((c) => (typeof c === 'string' ? c : c?.command))
          .filter(Boolean);

        for (const command of commands) {
          if (!command.includes('--push')) continue;

          const dockerfile = command
            .match(/(\S*Dockerfile\S*)/)?.[1]
            .replace('{projectRoot}', node.data.root);
          const source = dockerfile
            ? readFileSync(join(workspaceRoot, dockerfile), 'utf8')
            : '';
          if (BUILDS_PER_ARCHITECTURE.test(source)) continue;

          checked.push(projectName);
          const platforms = command.match(/--platform[= ](\S+)/)?.[1];
          if (platforms !== 'linux/amd64') {
            offenders.push(`${projectName}:${targetName} — ${platforms}`);
          }
        }
      }
    }

    // Guards the guard: a renamed executor or flag would otherwise pass empty.
    expect(checked).not.toEqual([]);
    expect(offenders).toEqual([]);
  });
});
