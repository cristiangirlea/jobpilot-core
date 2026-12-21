import { defineConfig, globalIgnores } from 'eslint/config'
import nextVitals from 'eslint-config-next/core-web-vitals'
import nextTs from 'eslint-config-next/typescript'

export default defineConfig([
  ...nextVitals,
  ...nextTs,
  globalIgnores(['.next/**', 'out/**', 'build/**', 'next-env.d.ts']),
  {
    // The files the Next.js config gives its React rules to.
    files: ['**/*.{js,jsx,mjs,ts,tsx,mts,cts}'],
    rules: {
      // Pages load their data and read the address in effects; moving that out is a change of its own.
      'react-hooks/set-state-in-effect': 'off',
      // An apostrophe or quote in text is not a typo, and a stray > or } already fails to parse.
      'react/no-unescaped-entities': 'off',
    },
  },
  {
    // Leaving a key out by naming it before a rest is deliberate.
    rules: { '@typescript-eslint/no-unused-vars': ['warn', { ignoreRestSiblings: true }] },
  },
  {
    // The tests are CommonJS and load modules with require.
    files: ['**/*.cjs'],
    rules: { '@typescript-eslint/no-require-imports': 'off' },
  },
])
