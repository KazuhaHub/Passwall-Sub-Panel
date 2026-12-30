// @vitest-environment jsdom
import { expect, it } from 'vitest'
import { removedGroups } from './useLineVisibility'

const data = { groups: [{ id: 1, name: 'VIP' }, { id: 2, name: 'Staff' }], node_groups: [1], saved_node_groups: [1, 2, 3], relays: [] }

it('names the groups a save would remove the node from, and says nothing while that is unknown', () => {
  expect(removedGroups({ status: 'ready', data })).toEqual(['Staff', '#3'])
  expect(removedGroups({ status: 'loading' })).toEqual([])
  expect(removedGroups({ status: 'error' })).toEqual([])
})
