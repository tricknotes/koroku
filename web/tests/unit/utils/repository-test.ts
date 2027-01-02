import { module, test } from 'qunit';
import { repositoryUrl } from 'koroku-console/utils/repository';

module('Unit | Utility | repository', function () {
  test('only a web address becomes a link', function (assert) {
    const url = (repo_full_name: string, repo_url: string) =>
      repositoryUrl({ repo_full_name, repo_url });

    assert.strictEqual(url('octo/blog', ''), 'https://github.com/octo/blog');
    assert.strictEqual(
      url('', 'https://git.example.com/octo/blog.git'),
      'https://git.example.com/octo/blog.git',
    );
    assert.strictEqual(url('', ''), null);
    assert.strictEqual(url('', 'file:///srv/blog.git'), null);
    assert.strictEqual(url('', 'javascript:alert(1)//https://x'), null);
  });
});
