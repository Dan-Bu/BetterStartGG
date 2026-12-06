#!/usr/bin/env node
// Downloads the start.gg GraphQL schema via introspection and writes it as
// SDL to schema/schema.graphql (input for genqlient code generation).
// Needs STARTGG_TOKEN in the repo's .env.
//
//   cd scripts && npm install && npm run introspect

import { writeFileSync, mkdirSync } from 'node:fs';
import { resolve, dirname } from 'node:path';
import { fileURLToPath } from 'node:url';
import { getIntrospectionQuery, buildClientSchema, printSchema } from 'graphql';

const root = resolve(dirname(fileURLToPath(import.meta.url)), '..');
process.loadEnvFile(resolve(root, '.env'));
const token = process.env.STARTGG_TOKEN;
if (!token) {
  console.error('STARTGG_TOKEN missing in .env');
  process.exit(1);
}

const res = await fetch('https://api.start.gg/gql/alpha', {
  method: 'POST',
  headers: { 'Content-Type': 'application/json', Authorization: `Bearer ${token}` },
  body: JSON.stringify({ query: getIntrospectionQuery({ descriptions: true }) }),
});
const body = await res.json();
if (!res.ok || body.errors || body.success === false) {
  console.error(`Introspection failed (HTTP ${res.status}):`, JSON.stringify(body.errors ?? body.message).slice(0, 500));
  process.exit(1);
}

const sdl = printSchema(buildClientSchema(body.data));
const out = resolve(root, 'schema', 'schema.graphql');
mkdirSync(dirname(out), { recursive: true });
writeFileSync(out, `# start.gg schema, introspected ${new Date().toISOString().slice(0, 10)}. Regenerate: cd scripts && npm run introspect\n\n${sdl}\n`);
console.log(`Wrote ${out} (${sdl.length} bytes)`);
