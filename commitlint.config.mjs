// Commit message rules, checked in CI on every pull request.
// Standard: Conventional Commits 1.0.0 plus the "seven rules". See CONTRIBUTING.md.
export default {
  extends: ['@commitlint/config-conventional'],
  rules: {
    'type-enum': [
      2,
      'always',
      ['feat', 'fix', 'docs', 'test', 'refactor', 'perf', 'build', 'ci', 'chore', 'revert'],
    ],
    'scope-enum': [
      2,
      'always',
      ['api', 'db', 'importer', 'web', 'live', 'ci', 'deps', 'docs', 'reports', 'release'],
    ],
    'header-max-length': [2, 'always', 72],
    'body-max-line-length': [2, 'always', 72],
    'subject-full-stop': [2, 'never', '.'],
  },
}
