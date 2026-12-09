import Controller from '@ember/controller';
import { tracked } from '@glimmer/tracking';

/**
 * `?section=compose` leads to the Compose setup of the resources tab and
 * opens it (ARCHITECTURE 9.1, 9.10).
 */
export default class AppResourcesController extends Controller {
  queryParams = ['section'];

  @tracked section = '';
}
