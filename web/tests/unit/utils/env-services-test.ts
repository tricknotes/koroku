import { module, test } from 'qunit';
import { envServiceChoices } from 'koroku-console/utils/env-services';

module('Unit | Utility | env-services', function () {
  test('every service receives the variables but the excluded ones', function (assert) {
    assert.deepEqual(
      envServiceChoices({
        running: ['web', 'db'],
        excluded: ['db', 'gone'],
        also: ['typed'],
      }),
      [
        { name: 'db', receives: false, unknown: false },
        { name: 'gone', receives: false, unknown: true },
        { name: 'typed', receives: true, unknown: true },
        { name: 'web', receives: true, unknown: false },
      ],
    );
  });

  test('no name is called unknown while the services are not known', function (assert) {
    assert.deepEqual(
      envServiceChoices({ running: null, excluded: ['db'], also: ['db'] }),
      [{ name: 'db', receives: false, unknown: false }],
    );
  });
});
