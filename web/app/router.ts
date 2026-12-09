import EmberRouter from '@embroider/router';
import config from 'koroku-console/config/environment';

export default class Router extends EmberRouter {
  location = config.locationType;
  rootURL = config.rootURL;
}

Router.map(function () {
  this.route('login');
  this.route('new-app', { path: '/apps/new' });
  this.route('app', { path: '/apps/:slug' }, function () {
    this.route('deploy');
    this.route('logs');
    this.route('resources');
    this.route('tasks');
    this.route('env');
    this.route('backups');
    this.route('settings', function () {
      this.route('publish');
      this.route('deploy');
      this.route('resources');
      this.route('backups');
      this.route('danger');
    });
  });
  this.route('system', function () {
    this.route('jobs');
    this.route('admin');
  });
  this.route('security');
  this.route('reauthenticated');
  this.route('not-found', { path: '/*path' });
});
