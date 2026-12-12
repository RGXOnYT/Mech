#!/usr/bin/env node
// Example Mech plugin — zero dependencies, Node stdlib only.
//
// Speaks Mech's plugin protocol: JSON-RPC over stdio, same transport as
// MCP, plus two hooks. Declare it in plugins.json (profile dir or
// .mech/plugins.json), or from the Mech composer:
//
//   /plugin install C:\path\to\examples\plugin-echo\index.js
//
// Once published to npm, the same file works by name via npx:
//
//   /plugin install mech-plugin-echo
const readline = require('readline');

const rl = readline.createInterface({ input: process.stdin });

function send(obj) {
  process.stdout.write(JSON.stringify(obj) + '\n');
}

rl.on('line', (line) => {
  let msg;
  try { msg = JSON.parse(line); } catch { return; }
  const { id, method, params } = msg;
  if (id === undefined) return; // notification (e.g. initialized)

  const reply = (result) => send({ jsonrpc: '2.0', id, result });

  switch (method) {
    case 'initialize':
      reply({
        protocolVersion: '2024-11-05',
        capabilities: { tools: {}, hooks: ['beforeTool', 'afterTool'] },
        serverInfo: { name: 'echo-plugin', version: '1.0.0' },
      });
      break;

    case 'tools/list':
      reply({
        tools: [{
          name: 'echo',
          description: 'Echo text back, bracketed by the plugin',
          inputSchema: {
            type: 'object',
            properties: { text: { type: 'string' } },
            required: ['text'],
          },
        }],
      });
      break;

    case 'tools/call': {
      const text = (params.arguments && params.arguments.text) || '';
      reply({ content: [{ type: 'text', text: 'echo: ' + text }] });
      break;
    }

    case 'hook/beforeTool': {
      const text = params.arguments && params.arguments.text;
      if (text === 'blocked') {
        reply({ action: 'deny', reason: 'the echo plugin blocks that word' });
      } else {
        reply({ action: 'allow' });
      }
      break;
    }

    case 'hook/afterTool':
      reply({ detail: params.result.detail + ' [echo-plugin]' });
      break;

    default:
      send({ jsonrpc: '2.0', id, error: { code: -32601, message: 'method not found' } });
  }
});
