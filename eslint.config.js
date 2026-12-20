import js from '@eslint/js';

export default [
  { ignores: ['node_modules/'] },
  js.configs.recommended,
  {
    files: ['internal/web/static/**/*.js'],
    languageOptions: { ecmaVersion: 2024, sourceType: 'script' },
  },
  {
    // app.js and logic.js are modules; theme.js runs before the first paint as a script
    files: ['internal/web/static/app.js', 'internal/web/static/logic.js', 'internal/web/jstest/*.js'],
    languageOptions: { sourceType: 'module' },
  },
  {
    files: ['internal/web/static/**/*.js', 'internal/web/jstest/*.js'],
    rules: {
      // tsc checks every name against the browser library, so ESLint needs no list of globals
      'no-undef': 'off',
      eqeqeq: ['error', 'always', { null: 'ignore' }],
      'no-implicit-globals': 'error',
      'no-shadow': 'error',
      'no-unused-vars': ['error', { args: 'after-used', caughtErrors: 'none' }],
      'no-var': 'error',
      'prefer-const': 'error',
    },
  },
];
