import Controller from '@ember/controller';
import { tracked } from '@glimmer/tracking';

/** `?section=<id>`: the section a link led to (ARCHITECTURE 9.1), or ''. */
export default class SectionController extends Controller {
  queryParams = ['section'];

  @tracked section = '';
}
