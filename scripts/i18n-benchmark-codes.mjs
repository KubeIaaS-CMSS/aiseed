// Resolve the store's benchmark code names without duplicating messages-owned values.
export function benchmarkErrorDeclarations(source, messageSources) {
  const declarations = new Map(messageSources.flatMap((text) =>
    [...text.matchAll(/\b(Error\w+)\s*=\s*"([A-Z0-9_]+)"/g)].map((match) => [match[1], match[2]])));
  const codes = new Set([...source.matchAll(/\bBenchmarkError\w+\s*=\s*"([A-Z0-9_]+)"/g)].map((match) => match[1]));
  const errors = [];
  for (const match of source.matchAll(/\b(BenchmarkError\w+)\s*=\s*messages\.(Error\w+)/g)) {
    const code = declarations.get(match[2]);
    if (code) codes.add(code);
    else errors.push(`${match[1]}: unresolved messages code ${match[2]}`);
  }
  return { codes, errors };
}
