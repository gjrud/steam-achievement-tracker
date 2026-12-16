import {describe, expect, test} from 'vitest'
import {matchesDiscoverySearch, sortByTitle} from './filter.js'

const titles = (games) => games.map((game) => game.name)

describe('matchesDiscoverySearch', () => {
  const card = {name: 'Pack Title', setName: 'Raw Set', gameName: 'Base Game'}

  test('an empty query matches every card', () => {
    expect(matchesDiscoverySearch(card, '')).toBe(true)
  })

  test('matches the set title, the raw set name or the base game name', () => {
    expect(matchesDiscoverySearch(card, 'pack title')).toBe(true)
    expect(matchesDiscoverySearch(card, 'raw')).toBe(true)
    expect(matchesDiscoverySearch(card, 'base')).toBe(true)
  })

  test('does not match on anything else, and tolerates missing fields', () => {
    expect(matchesDiscoverySearch(card, 'nothing here')).toBe(false)
    expect(matchesDiscoverySearch({name: 'Only Name'}, 'only')).toBe(true)
    expect(matchesDiscoverySearch({name: 'Only Name'}, 'base')).toBe(false)
  })
})

describe('sortByTitle', () => {
  test('sorts by title case-insensitively, and breaks a case-only tie the way localeCompare does', () => {
    // Codepoint order would put the capital first ('Cherry' < 'apple'); a case-insensitive sort does not.
    const games = [{name: 'banana'}, {name: 'Cherry'}, {name: 'apple'}]
    expect(titles(sortByTitle(games))).toEqual(['apple', 'banana', 'Cherry'])

    // Same letters, different case: the order is whatever localeCompare gives in the running locale (lowercase first in
    // most), and it is the same for either input order.
    const tieOrder = ['Apple', 'apple'].sort((a, b) => a.localeCompare(b))
    expect(titles(sortByTitle([{name: 'Apple'}, {name: 'apple'}]))).toEqual(tieOrder)
    expect(titles(sortByTitle([{name: 'apple'}, {name: 'Apple'}]))).toEqual(tieOrder)
  })

  test('returns a new array and leaves the input order alone', () => {
    const games = [{name: 'b'}, {name: 'a'}]
    const sorted = sortByTitle(games)
    expect(sorted).not.toBe(games)
    expect(titles(games)).toEqual(['b', 'a'])
  })

  test('treats a missing list as empty', () => {
    expect(sortByTitle(undefined)).toEqual([])
  })
})
