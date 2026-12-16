import {cleanup, fireEvent, render, screen} from '@testing-library/svelte'
import userEvent from '@testing-library/user-event'
import {afterEach, describe, expect, test, vi} from 'vitest'
import DashboardShell from './DashboardShell.svelte'
import {formatPlaytime, integer, pct} from '../format.js'
import {cardProgress, completionLabel, gameTitle, gameWarning, hasAchievements, missingAvgUnlockLabel, shouldShowSyncErrorMessage} from '../game.js'
import {gameTags, tagLabel, tagTone, toneClass} from '../tag.js'

afterEach(() => {
  cleanup()
})

// Lists are empty, so none of the formatting helpers the shell passes down to the cards is called.
const noop = () => ''
function shellProps(overrides = {}) {
  return {
    state: {},
    gameTitle: noop,
    gameWarning: noop,
    formatPlaytime: noop,
    toneClass: noop,
    tagTone: noop,
    tagLabel: noop,
    integer: (n) => String(n ?? 0),
    pct: noop,
    cardProgress: noop,
    completionLabel: noop,
    missingAvgUnlockLabel: noop,
    hasAchievements: () => true,
    shouldShowSyncErrorMessage: () => false,
    showDisabledReasonLabel: noop,
    ...overrides
  }
}

const searchBox = () => screen.getByPlaceholderText('Search games in this view')
const clearButton = () => screen.queryByRole('button', {name: 'Clear search'})

describe('DashboardShell search clear button', () => {
  test('is hidden while the search is empty and appears once text is typed', async () => {
    const user = userEvent.setup()
    render(DashboardShell, {props: shellProps()})

    expect(clearButton()).not.toBeInTheDocument()
    await user.type(searchBox(), 'had')

    expect(clearButton()).toBeInTheDocument()
  })

  test('is a labelled type=button with a decorative 16px icon', async () => {
    const user = userEvent.setup()
    render(DashboardShell, {props: shellProps()})
    await user.type(searchBox(), 'x')

    const button = screen.getByRole('button', {name: 'Clear search'})
    expect(button).toHaveAttribute('type', 'button')
    const svg = button.querySelector('svg')
    expect(svg).toHaveAttribute('aria-hidden', 'true')
    expect(svg).toHaveAttribute('focusable', 'false')
    expect(svg).toHaveAttribute('viewBox', '0 0 16 16')
    expect(svg).toHaveAttribute('width', '16')
    expect(svg).toHaveAttribute('height', '16')
  })

  test('shows for a search supplied by the parent', () => {
    render(DashboardShell, {props: shellProps({viewSearch: 'hades'})})

    expect(searchBox()).toHaveValue('hades')
    expect(clearButton()).toBeInTheDocument()
  })

  test('a parent reset to an empty search empties the input and hides the button', async () => {
    const {rerender} = render(DashboardShell, {props: shellProps({viewSearch: 'hades'})})

    await rerender({viewSearch: ''})

    expect(searchBox()).toHaveValue('')
    expect(clearButton()).not.toBeInTheDocument()
  })

  test('a parent-supplied search fills the input and shows the button', async () => {
    const {rerender} = render(DashboardShell, {props: shellProps({viewSearch: ''})})
    expect(clearButton()).not.toBeInTheDocument()

    await rerender({viewSearch: 'hades'})

    expect(searchBox()).toHaveValue('hades')
    expect(clearButton()).toBeInTheDocument()
  })

  test('click clears the text, reports it to the parent, focuses the input and hides itself', async () => {
    const onViewSearch = vi.fn()
    const user = userEvent.setup()
    render(DashboardShell, {props: shellProps({onViewSearch})})
    await user.type(searchBox(), 'had')
    onViewSearch.mockClear()

    await user.click(clearButton())

    expect(onViewSearch).toHaveBeenCalledTimes(1)
    expect(onViewSearch).toHaveBeenCalledWith('')
    expect(searchBox()).toHaveValue('')
    expect(searchBox()).toHaveFocus()
    expect(clearButton()).not.toBeInTheDocument()
  })

  test('is not rendered on Settings, where there is no search input', () => {
    render(DashboardShell, {props: shellProps({activeView: 'settings', viewSearch: 'hades'})})

    expect(screen.queryByPlaceholderText('Search games in this view')).not.toBeInTheDocument()
    expect(clearButton()).not.toBeInTheDocument()
  })
})

describe('DashboardShell Discovery view', () => {
  const card = (overrides = {}) => ({
    appid: 4000,
    groupId: 1,
    entryKey: '4000:1',
    name: 'PowerWash Simulator 2 – Pack',
    setName: 'Pack',
    gameName: 'PowerWash Simulator 2',
    dlcAppId: 4173830,
    coverKind: '',
    coverUrl: '',
    playtimeForever: 620,
    totalAchievements: 12,
    globalAvgPercent: 59.4,
    completedSets: 2,
    ...overrides
  })
  // The real helpers App passes to the shell, so Discovery cards render exactly like the other views.
  const realShell = (overrides = {}) => shellProps({
    gameTitle, gameWarning, formatPlaytime, toneClass, tagTone, tagLabel, integer, pct, cardProgress, completionLabel,
    missingAvgUnlockLabel, hasAchievements, shouldShowSyncErrorMessage,
    activeView: 'discovery',
    ...overrides
  })
  const bodyOf = (article) => [...article.querySelector('.game-body').children].map((el) => el.tagName.toLowerCase() + (el.className ? `.${el.className}` : ''))

  test('renders each Discovery entry through GameCard as a bare grid, with no section header or count', () => {
    const {container} = render(DashboardShell, {props: realShell({
      filteredDiscovery: [card(), card({appid: 5000, groupId: 2, entryKey: '5000:2', name: 'Other Pack', gameName: 'Other Game', globalAvgPercent: null, playtimeForever: 0})]
    })})

    expect(screen.getByRole('heading', {name: 'PowerWash Simulator 2 – Pack'})).toBeInTheDocument()
    expect(screen.getByRole('heading', {name: 'Other Pack'})).toBeInTheDocument()
    expect(screen.queryByText('PowerWash Simulator 2')).not.toBeInTheDocument()
    expect(screen.getAllByRole('article')).toHaveLength(2)
    expect(container.querySelector('.game-grid')).toBeInTheDocument()
    expect(container.querySelector('.section-block')).not.toBeInTheDocument()
    expect(container.querySelector('.pill')).not.toBeInTheDocument()
  })

  test('a card shows chips Set, DLC, Not owned in tag order, an empty bar, 0 / N with playtime and one missing-avg line', () => {
    render(DashboardShell, {props: realShell({filteredDiscovery: [card()]})})

    const article = screen.getByRole('heading', {name: 'PowerWash Simulator 2 – Pack'}).closest('article')
    const chips = [...article.querySelectorAll('.tag-list .tag')]
    expect(chips.map((chip) => chip.textContent)).toEqual(['Set', 'DLC', 'Not owned'])
    expect(chips.map((chip) => chip.className)).toEqual(['tag tone-neutral', 'tag tone-neutral', 'tag tone-danger'])
    expect(article.querySelector('.progress')).toHaveAttribute('aria-label', '0 / 12')
    expect(article.querySelector('.progress span')).toHaveTextContent('0%')
    expect(article.querySelector('.bar').getAttribute('style')).toContain('width: 0%')
    expect([...article.querySelector('.meta').children].map((el) => el.textContent)).toEqual(['0 / 12', '10h 20m'])
    expect(screen.getAllByText(/Missing avg unlock/)).toHaveLength(1)
    expect(screen.getByText('Missing avg unlock: 59.4%')).toBeInTheDocument()
    expect(bodyOf(article)).toEqual(['h3', 'div.tag-list', 'div.progress', 'div.meta', 'p.missing'])
    expect(screen.queryByText(/sets? completed/)).not.toBeInTheDocument()
    expect(screen.queryByText(/Global avg/)).not.toBeInTheDocument()
  })

  test('omits the missing-avg line when the global rate is unknown', () => {
    render(DashboardShell, {props: realShell({filteredDiscovery: [card({globalAvgPercent: null})]})})

    const article = screen.getByRole('article')
    expect(screen.queryByText(/Missing avg unlock/)).not.toBeInTheDocument()
    expect(bodyOf(article)).toEqual(['h3', 'div.tag-list', 'div.progress', 'div.meta'])
  })

  test('shows a whole-number rate without a decimal', () => {
    render(DashboardShell, {props: realShell({filteredDiscovery: [card({globalAvgPercent: 40})]})})

    expect(screen.getByText('Missing avg unlock: 40%')).toBeInTheDocument()
  })

  test('uses the cover image, landscape for header and main kinds', () => {
    const {unmount} = render(DashboardShell, {props: realShell({filteredDiscovery: [card({coverUrl: 'https://cdn.example/header.jpg', coverKind: 'header'})]})})

    const cover = screen.getByRole('article').querySelector('.cover')
    expect(cover).toHaveClass('cover-landscape')
    expect(cover.getAttribute('style')).toContain('https://cdn.example/header.jpg')
    expect(cover.querySelector('img')).toHaveAttribute('src', 'https://cdn.example/header.jpg')
    unmount()

    render(DashboardShell, {props: realShell({filteredDiscovery: [card({coverUrl: 'https://cdn.example/portrait.jpg', coverKind: 'library'})]})})
    expect(screen.getByRole('article').querySelector('.cover')).not.toHaveClass('cover-landscape')
  })

  test('falls back to the title initial and Missing cover without a cover URL', () => {
    render(DashboardShell, {props: realShell({filteredDiscovery: [card({name: 'zeta pack'})]})})

    const placeholder = screen.getByRole('article').querySelector('.cover-placeholder')
    expect(placeholder).toHaveTextContent('Z')
    expect(placeholder).toHaveTextContent('Missing cover')
  })

  test('a right click on a card prevents the native menu and passes the card to onOpenGameMenu', async () => {
    const onOpenGameMenu = vi.fn()
    render(DashboardShell, {props: realShell({filteredDiscovery: [card()], onOpenGameMenu})})

    const notPrevented = await fireEvent.contextMenu(screen.getByRole('article'))

    expect(notPrevented).toBe(false)
    expect(onOpenGameMenu).toHaveBeenCalledOnce()
    expect(onOpenGameMenu.mock.calls[0][1]).toMatchObject({appid: 4000, groupId: 1, entryKey: '4000:1', name: 'PowerWash Simulator 2 – Pack'})
  })

  test('a flagged card shows Not interested after Not owned, and the others do not', () => {
    render(DashboardShell, {props: realShell({filteredDiscovery: [card({notInterested: true}), card({appid: 5000, groupId: 2, entryKey: '5000:2', name: 'Other Pack', notInterested: false})]})})

    const [flagged, plain] = screen.getAllByRole('article')
    expect([...flagged.querySelectorAll('.tag-list .tag')].map((chip) => chip.textContent)).toEqual(['Set', 'DLC', 'Not owned', 'Not interested'])
    expect([...plain.querySelectorAll('.tag-list .tag')].map((chip) => chip.textContent)).toEqual(['Set', 'DLC', 'Not owned'])
  })

  test('shows the Discovery tag filter panel labelled for Discovery when a chip is offered', () => {
    render(DashboardShell, {props: realShell({
      filteredDiscovery: [card({notInterested: true})],
      tagFilterGames: [card({notInterested: true})],
      visibleTagFilterOptions: ['not_interested'],
      tagFilterCounts: {not_interested: 1}
    })})

    const panel = screen.getByLabelText('Filter discovery games by tag')
    expect([...panel.querySelectorAll('.tag-filter')].map((chip) => chip.textContent)).toEqual(['All 1', 'Not interested 1'])
    expect(screen.queryByLabelText('Filter not completed games by tag')).not.toBeInTheDocument()
  })

  test('shows the Discovery tag filter panel with only the All chip when no chip is offered', () => {
    render(DashboardShell, {props: realShell({filteredDiscovery: [card()], visibleTagFilterOptions: [], tagFilterCounts: {}, tagFilterGames: [card()]})})

    const panel = screen.getByLabelText('Filter discovery games by tag')
    expect([...panel.querySelectorAll('.tag-filter')].map((chip) => chip.textContent)).toEqual(['All 1'])
    expect(searchBox()).toBeInTheDocument()
  })

  test('keeps the Discovery tag filter panel visible with an empty list', () => {
    render(DashboardShell, {props: realShell({filteredDiscovery: [], visibleTagFilterOptions: [], tagFilterCounts: {}, tagFilterGames: []})})

    const panel = screen.getByLabelText('Filter discovery games by tag')
    expect([...panel.querySelectorAll('.tag-filter')].map((chip) => chip.textContent)).toEqual(['All 0'])
    expect(screen.getByText('No unowned DLC with achievements found.')).toBeInTheDocument()
  })

  test('shows the empty state when there are no unowned DLC sets', () => {
    render(DashboardShell, {props: shellProps({activeView: 'discovery', filteredDiscovery: []})})

    expect(screen.getByText('No unowned DLC with achievements found.')).toBeInTheDocument()
    expect(screen.queryByText('No games match the current filters.')).not.toBeInTheDocument()
  })

  test('shows the no-results state when the search filters every card out', () => {
    render(DashboardShell, {props: shellProps({activeView: 'discovery', filteredDiscovery: [], viewFiltered: true, viewSearch: 'zzz'})})

    expect(screen.getByText('No games match the current filters.')).toBeInTheDocument()
    expect(screen.queryByText('No unowned DLC with achievements found.')).not.toBeInTheDocument()
  })

  test('shows the search box and, with no flagged card, a Discovery tag filter panel with only the All chip', () => {
    render(DashboardShell, {props: shellProps({
      activeView: 'discovery',
      filteredDiscovery: [card()],
      visibleTagFilterOptions: [],
      tagFilterCounts: {not_interested: 0},
      tagFilterGames: [card()]
    })})

    expect(searchBox()).toBeInTheDocument()
    const panel = screen.getByLabelText('Filter discovery games by tag')
    expect([...panel.querySelectorAll('.tag-filter')].map((chip) => chip.textContent)).toEqual(['All 1'])
    expect(screen.queryByLabelText(/Filter (not completed|completed) games by tag/)).not.toBeInTheDocument()
  })
})
