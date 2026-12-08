import AppTabRoute from 'koroku-console/utils/app-tab-route';

/**
 * A page of the app detail that a link can open at one of its sections
 * (`?section=<id>`, ARCHITECTURE 9.1). Following such a link, or moving
 * between the sections, does not add a history entry of its own.
 */
export default class SectionRoute extends AppTabRoute {
  queryParams = { section: { replace: true } };
}
