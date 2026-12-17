import {cleanup, fireEvent, render, screen, waitFor, within} from '@testing-library/svelte'
import userEvent from '@testing-library/user-event'
import {tick} from 'svelte'
import {afterEach, describe, expect, test, vi} from 'vitest'
import App from './App.svelte'
import {__resetWailsMocks, __setWailsMocks} from './test/wails-app-mock.js'
import {RuntimeError} from './test/wails-runtime-mock.js'
import {
  baseState,
  dashboardState,
  discoveryCard,
  emitSyncChanged,
  failureMessage,
  game,
  hadesGame,
  missingKeyState,
  openClearDialog,
  openHadesMenu,
  profileSetupState,
  rejecting,
  syncingState
} from './test/app-fixtures.js'

afterEach(() => {
  cleanup()
  __resetWailsMocks()
  vi.restoreAllMocks()
})

describe('App setup states', () => {
  test('shows missing API key setup and retries key lookup', async () => {
    const retry = vi.fn(async () => profileSetupState())
    __setWailsMocks({
      GetAppState: vi.fn(async () => missingKeyState()),
      RetryAPIKey: retry
    })

    render(App)

    expect(await screen.findByRole('heading', {name: 'Steam Web API key missing'})).toBeInTheDocument()
    expect(screen.queryByText(/secret-tool/)).not.toBeInTheDocument()
    expect(screen.getByLabelText('Steam Web API key')).toHaveAttribute('type', 'password')
    expect(screen.getByText(/Paste your Steam Web API key\. It is stored only in your system keyring \(Secret Service on Linux, Credential Manager on Windows\)\./)).toBeInTheDocument()
    expect(screen.queryByText(/Create one at/)).not.toBeInTheDocument()
    expect(screen.getByRole('link', {name: 'Get a Steam Web API key'})).toHaveAttribute('href', 'https://steamcommunity.com/dev/apikey')
    expect(screen.getByLabelText('Steam Web API key')).toHaveFocus()

    await fireEvent.click(screen.getByRole('button', {name: 'Retry key lookup'}))

    expect(retry).toHaveBeenCalledOnce()
    expect(await screen.findByRole('heading', {name: 'Connect your profile'})).toBeInTheDocument()
  })

  test('shows the keyring sentence as is on the missing key screen', async () => {
    const keyringSentence = 'Could not access the system keyring. Make sure it is unlocked, then try again.'
    __setWailsMocks({
      GetAppState: vi.fn(async () => ({...missingKeyState(), apiKeyError: keyringSentence}))
    })

    render(App)

    expect(await screen.findByRole('heading', {name: 'Steam Web API key missing'})).toBeInTheDocument()
    expect(screen.getByText(keyringSentence)).toBeInTheDocument()
    expect(screen.queryByText(/System keyring error/)).not.toBeInTheDocument()
  })

  test('validates and saves a Steam profile', async () => {
    const preview = {steamId64: '76561198000000000', displayName: 'Test Player', avatarUrl: ''}
    const validate = vi.fn(async () => preview)
    const save = vi.fn(async () => dashboardState())
    __setWailsMocks({
      GetAppState: vi.fn(async () => profileSetupState()),
      ValidateProfile: validate,
      SaveProfile: save
    })
    const user = userEvent.setup()

    render(App)

    await user.type(await screen.findByPlaceholderText(/SteamID64/), 'test-player')
    await user.click(screen.getByRole('button', {name: 'Validate'}))

    expect(validate).toHaveBeenCalledWith('test-player')
    expect(await screen.findByText('Profile found')).toBeInTheDocument()
    expect(screen.getByRole('heading', {name: 'Test Player'})).toBeInTheDocument()

    await user.click(screen.getByRole('button', {name: 'Save and sync'}))

    expect(save).toHaveBeenCalledWith(preview)
    expect(await screen.findByRole('heading', {name: 'Dashboard'})).toBeInTheDocument()
  })

  test('shows startup init errors with log path', async () => {
    __setWailsMocks({GetAppState: vi.fn(async () => ({...baseState(), initError: 'database failed'}))})

    render(App)

    expect(await screen.findByRole('heading', {name: 'Startup failed'})).toBeInTheDocument()
    expect(screen.getByText('database failed')).toBeInTheDocument()
    expect(screen.getByText(/app.log/)).toBeInTheDocument()
    expect(screen.queryByText(/App folder:/)).not.toBeInTheDocument()
  })

  test('names the app folder when startup failed before a log file existed', async () => {
    __setWailsMocks({
      GetAppState: vi.fn(async () => ({...baseState(), initError: 'The app could not create its folders.', logFile: ''}))
    })

    render(App)

    expect(await screen.findByRole('heading', {name: 'Startup failed'})).toBeInTheDocument()
    expect(screen.getByText('The app could not create its folders.')).toBeInTheDocument()
    expect(screen.getByText('App folder: /xdg/data/steam-achievement-tracker')).toBeInTheDocument()
    expect(screen.queryByText(/Check /)).not.toBeInTheDocument()
  })

  test('shows a generic sentence, not the text, for a frontend or argument error', async () => {
    __setWailsMocks({
      GetAppState: vi.fn(async () => dashboardState()),
      SyncNow: vi.fn(async () => {
        throw new TypeError('Cannot read properties of undefined (reading "appid")')
      })
    })
    const user = userEvent.setup()

    render(App)
    await user.click(await screen.findByRole('button', {name: 'Sync now'}))

    expect(await screen.findByText('Something went wrong. See the log file for details.')).toBeInTheDocument()
    expect(screen.queryByText(/Cannot read properties/)).not.toBeInTheDocument()
  })
})

// SaveAPIKey is covered here on its own, not in the shared error table below: its error is shown by the key form, App
// rethrows instead of setting its banner, and no beginAction is involved.
describe('App API key', () => {
  const profilePreview = {steamId64: '76561198000000000', displayName: 'Test Player', avatarUrl: ''}
  const keyField = () => screen.getByLabelText('Steam Web API key')
  const pendingCall = () => {
    const pending = {}
    pending.fn = vi.fn(() => new Promise((resolve) => {
      pending.resolve = resolve
    }))
    return pending
  }

  test('saves a key from the missing-key screen (trimmed) and moves on to the profile screen', async () => {
    const saveKey = vi.fn(async () => {})
    __setWailsMocks({
      GetAppState: vi.fn().mockResolvedValueOnce(missingKeyState()).mockResolvedValue(profileSetupState()),
      SaveAPIKey: saveKey
    })
    const user = userEvent.setup()

    render(App)
    await user.type(await screen.findByLabelText('Steam Web API key'), '  steam-key  ')
    await user.click(screen.getByRole('button', {name: 'Save key'}))

    expect(saveKey).toHaveBeenCalledWith('steam-key')
    expect(await screen.findByRole('heading', {name: 'Connect your profile'})).toBeInTheDocument()
  })

  test('a rejected SaveAPIKey is shown once by the key form, clears the input, and keeps the key out of the text', async () => {
    __setWailsMocks({
      GetAppState: vi.fn(async () => missingKeyState()),
      SaveAPIKey: rejecting()
    })
    const user = userEvent.setup()

    render(App)
    const input = await screen.findByLabelText('Steam Web API key')
    await user.type(input, 'steam-key')
    await user.click(screen.getByRole('button', {name: 'Save key'}))

    expect(await screen.findByText(failureMessage)).toBeInTheDocument()
    expect(screen.getAllByText(failureMessage)).toHaveLength(1)
    expect(input).toHaveValue('')
    expect(input).toHaveFocus()
    expect(document.body.textContent).not.toContain('steam-key')
    expect(screen.getByRole('heading', {name: 'Steam Web API key missing'})).toBeInTheDocument()
  })

  test('a failed save that drops focus puts focus back in the key field', async () => {
    // Submit with Enter so the field keeps focus while it is disabled (jsdom does not blur on disable). The handler
    // blurs it before rejecting, as WebKit does, so the form must refocus once the field is enabled; focus() on a
    // still-disabled field does nothing.
    __setWailsMocks({
      GetAppState: vi.fn(async () => missingKeyState()),
      SaveAPIKey: vi.fn(async () => {
        document.activeElement?.blur()
        throw new RuntimeError(failureMessage)
      })
    })
    const user = userEvent.setup()

    render(App)
    const input = await screen.findByLabelText('Steam Web API key')
    await user.type(input, 'steam-key{Enter}')

    expect(await screen.findByText(failureMessage)).toBeInTheDocument()
    expect(input).toBeEnabled()
    expect(input).toHaveFocus()
  })

  test('Retry key lookup and the key form refuse work while a save is pending', async () => {
    const save = pendingCall()
    const retry = vi.fn(async () => profileSetupState())
    __setWailsMocks({
      GetAppState: vi.fn().mockResolvedValueOnce(missingKeyState()).mockResolvedValue(profileSetupState()),
      SaveAPIKey: save.fn,
      RetryAPIKey: retry
    })
    const user = userEvent.setup()

    render(App)
    await user.type(await screen.findByLabelText('Steam Web API key'), 'steam-key')
    await user.click(screen.getByRole('button', {name: 'Save key'}))

    expect(await screen.findByRole('button', {name: 'Saving…'})).toBeDisabled()
    expect(keyField()).toBeDisabled()
    expect(screen.getByRole('button', {name: 'Retry key lookup'})).toBeDisabled()
    await user.click(screen.getByRole('button', {name: 'Retry key lookup'}))
    expect(retry).not.toHaveBeenCalled()

    // A submit that reaches the form (what Enter does) is refused while the save is pending.
    await fireEvent.submit(keyField().closest('form'))
    expect(save.fn).toHaveBeenCalledOnce()

    save.resolve()
    expect(await screen.findByRole('heading', {name: 'Connect your profile'})).toBeInTheDocument()
  })

  test('profile screen: the Replace key form links to the Steam key page', async () => {
    __setWailsMocks({GetAppState: vi.fn(async () => profileSetupState())})
    const user = userEvent.setup()

    render(App)
    await user.click(await screen.findByRole('button', {name: 'Replace key'}))

    expect(screen.getByRole('link', {name: 'Get a Steam Web API key'})).toHaveAttribute('href', 'https://steamcommunity.com/dev/apikey')
  })

  test('profile screen: Replace key saves, drops the stale preview, keeps the profile input, and Validate works again', async () => {
    const validate = vi.fn(async () => profilePreview)
    const saveKey = vi.fn(async () => {})
    __setWailsMocks({
      GetAppState: vi.fn(async () => profileSetupState()),
      ValidateProfile: validate,
      SaveAPIKey: saveKey
    })
    const user = userEvent.setup()

    render(App)
    const profileInput = await screen.findByPlaceholderText(/SteamID64/)
    await user.type(profileInput, 'test-player')
    await user.click(screen.getByRole('button', {name: 'Validate'}))
    expect(await screen.findByText('Profile found')).toBeInTheDocument()

    await user.click(screen.getByRole('button', {name: 'Replace key'}))
    expect(keyField()).toHaveFocus()
    await user.type(keyField(), 'new-key')
    await user.click(screen.getByRole('button', {name: 'Save key'}))

    expect(saveKey).toHaveBeenCalledWith('new-key')
    await waitFor(() => expect(screen.queryByLabelText('Steam Web API key')).not.toBeInTheDocument())
    expect(screen.queryByText('Profile found')).not.toBeInTheDocument()
    expect(profileInput).toHaveValue('test-player')
    expect(screen.getByRole('button', {name: 'Replace key'})).toHaveAttribute('aria-expanded', 'false')

    await user.click(screen.getByRole('button', {name: 'Validate'}))
    expect(validate).toHaveBeenCalledTimes(2)
    expect(validate).toHaveBeenLastCalledWith('test-player')
    expect(await screen.findByText('Profile found')).toBeInTheDocument()
  })

  test('a successful key save clears an earlier Validate error', async () => {
    __setWailsMocks({
      GetAppState: vi.fn(async () => profileSetupState()),
      ValidateProfile: vi.fn().mockRejectedValueOnce(new RuntimeError('No Steam profile was found for that account.')),
      SaveAPIKey: vi.fn(async () => {})
    })
    const user = userEvent.setup()

    render(App)
    await user.type(await screen.findByPlaceholderText(/SteamID64/), 'nobody')
    await user.click(screen.getByRole('button', {name: 'Validate'}))
    expect(await screen.findByText('No Steam profile was found for that account.')).toBeInTheDocument()

    await user.click(screen.getByRole('button', {name: 'Replace key'}))
    await user.type(keyField(), 'new-key')
    await user.click(screen.getByRole('button', {name: 'Save key'}))

    await waitFor(() => expect(screen.queryByText('No Steam profile was found for that account.')).not.toBeInTheDocument())
  })

  test('a failed key save on the profile screen keeps the form open with its error', async () => {
    __setWailsMocks({
      GetAppState: vi.fn(async () => profileSetupState()),
      SaveAPIKey: rejecting()
    })
    const user = userEvent.setup()

    render(App)
    await user.click(await screen.findByRole('button', {name: 'Replace key'}))
    const input = keyField()
    await user.type(input, 'bad-key')
    await user.click(screen.getByRole('button', {name: 'Save key'}))

    expect(await screen.findByText(failureMessage)).toBeInTheDocument()
    expect(screen.getAllByText(failureMessage)).toHaveLength(1)
    expect(input).toHaveValue('')
    expect(input).toHaveFocus()
    expect(screen.getByRole('button', {name: 'Replace key'})).toHaveAttribute('aria-expanded', 'true')
    expect(keyField()).toBe(input)
    expect(document.body.textContent).not.toContain('bad-key')
  })

  test('Validate and Save and sync are blocked while a key save is pending, including Enter in the profile input', async () => {
    const validate = vi.fn(async () => profilePreview)
    const save = pendingCall()
    __setWailsMocks({
      GetAppState: vi.fn(async () => profileSetupState()),
      ValidateProfile: validate,
      SaveAPIKey: save.fn
    })
    const user = userEvent.setup()

    render(App)
    const profileInput = await screen.findByPlaceholderText(/SteamID64/)
    await user.type(profileInput, 'test-player')
    await user.click(screen.getByRole('button', {name: 'Validate'}))
    expect(await screen.findByText('Profile found')).toBeInTheDocument()

    await user.click(screen.getByRole('button', {name: 'Replace key'}))
    await user.type(keyField(), 'new-key')
    await user.click(screen.getByRole('button', {name: 'Save key'}))

    expect(await screen.findByRole('button', {name: 'Saving…'})).toBeDisabled()
    expect(screen.getByRole('button', {name: 'Replace key'})).toBeDisabled()
    expect(screen.getByRole('button', {name: 'Validate'})).toBeDisabled()
    expect(screen.getByRole('button', {name: 'Save and sync'})).toBeDisabled()
    await fireEvent.keyDown(profileInput, {key: 'Enter'})
    expect(validate).toHaveBeenCalledOnce()

    save.resolve()
    await waitFor(() => expect(screen.queryByLabelText('Steam Web API key')).not.toBeInTheDocument())
    expect(screen.queryByText('Profile found')).not.toBeInTheDocument()
    expect(screen.getByRole('button', {name: 'Validate'})).toBeEnabled()
  })

  test('Enter pressed twice while a Validate is in flight calls ValidateProfile once', async () => {
    let resolveValidate
    const validate = vi.fn(() => new Promise((resolve) => {
      resolveValidate = resolve
    }))
    __setWailsMocks({GetAppState: vi.fn(async () => profileSetupState()), ValidateProfile: validate})

    render(App)
    const input = await screen.findByPlaceholderText(/SteamID64/)
    await fireEvent.input(input, {target: {value: 'test-player'}})
    await fireEvent.keyDown(input, {key: 'Enter'})
    await fireEvent.keyDown(input, {key: 'Enter'})

    expect(validate).toHaveBeenCalledOnce()
    resolveValidate(profilePreview)
    expect(await screen.findByText('Profile found')).toBeInTheDocument()
  })

  test('a Validate result that lands after the input changed is dropped, and Validate runs again', async () => {
    const pending = []
    const validate = vi.fn(() => new Promise((resolve, reject) => {
      pending.push({resolve, reject})
    }))
    __setWailsMocks({GetAppState: vi.fn(async () => profileSetupState()), ValidateProfile: validate})

    render(App)
    const input = await screen.findByPlaceholderText(/SteamID64/)
    await fireEvent.input(input, {target: {value: 'old-player'}})
    await fireEvent.click(screen.getByRole('button', {name: 'Validate'}))
    await fireEvent.input(input, {target: {value: 'new-player'}})

    pending[0].resolve(profilePreview)
    await waitFor(() => expect(screen.getByRole('button', {name: 'Validate'})).toBeEnabled())
    expect(screen.queryByText('Profile found')).not.toBeInTheDocument()

    await fireEvent.click(screen.getByRole('button', {name: 'Validate'}))
    expect(validate).toHaveBeenCalledTimes(2)
    expect(validate).toHaveBeenLastCalledWith('new-player')
    pending[1].resolve(profilePreview)
    expect(await screen.findByText('Profile found')).toBeInTheDocument()
  })

  test('a Validate error for input the user has since changed is not shown', async () => {
    const pending = []
    const validate = vi.fn(() => new Promise((resolve, reject) => {
      pending.push({resolve, reject})
    }))
    __setWailsMocks({GetAppState: vi.fn(async () => profileSetupState()), ValidateProfile: validate})

    render(App)
    const input = await screen.findByPlaceholderText(/SteamID64/)
    await fireEvent.input(input, {target: {value: 'old-player'}})
    await fireEvent.click(screen.getByRole('button', {name: 'Validate'}))
    await fireEvent.input(input, {target: {value: 'new-player'}})

    pending[0].reject(new RuntimeError('No Steam profile was found for that account.'))
    await waitFor(() => expect(screen.getByRole('button', {name: 'Validate'})).toBeEnabled())
    expect(screen.queryByText('No Steam profile was found for that account.')).not.toBeInTheDocument()
  })

  test('the profile key form is disabled while a profile is being validated', async () => {
    let resolveValidate
    __setWailsMocks({
      GetAppState: vi.fn(async () => profileSetupState()),
      ValidateProfile: vi.fn(() => new Promise((resolve) => {
        resolveValidate = resolve
      }))
    })
    const user = userEvent.setup()

    render(App)
    await user.type(await screen.findByPlaceholderText(/SteamID64/), 'test-player')
    await user.click(screen.getByRole('button', {name: 'Validate'}))
    await user.click(screen.getByRole('button', {name: 'Replace key'}))

    expect(keyField()).toBeDisabled()
    expect(screen.getByRole('button', {name: 'Save key'})).toBeDisabled()

    resolveValidate(profilePreview)
    expect(await screen.findByText('Profile found')).toBeInTheDocument()
    expect(keyField()).toBeEnabled()
  })

  test('the profile key form is disabled while the profile is being saved', async () => {
    const saveProfile = pendingCall()
    __setWailsMocks({
      GetAppState: vi.fn(async () => profileSetupState()),
      ValidateProfile: vi.fn(async () => profilePreview),
      SaveProfile: saveProfile.fn
    })
    const user = userEvent.setup()

    render(App)
    await user.type(await screen.findByPlaceholderText(/SteamID64/), 'test-player')
    await user.click(screen.getByRole('button', {name: 'Validate'}))
    expect(await screen.findByText('Profile found')).toBeInTheDocument()
    await user.click(screen.getByRole('button', {name: 'Save and sync'}))
    await user.click(screen.getByRole('button', {name: 'Replace key'}))

    expect(keyField()).toBeDisabled()
    expect(screen.getByRole('button', {name: 'Save key'})).toBeDisabled()

    saveProfile.resolve(dashboardState())
    expect(await screen.findByRole('heading', {name: 'Dashboard'})).toBeInTheDocument()
  })

  test('Settings has no Steam key section; key replacement is only on the profile screen', async () => {
    __setWailsMocks({GetAppState: vi.fn(async () => dashboardState())})
    const user = userEvent.setup()

    render(App)
    await user.click(await screen.findByRole('button', {name: 'Settings'}))

    expect(await screen.findByRole('heading', {name: 'Settings'})).toBeInTheDocument()
    expect(screen.queryByRole('button', {name: 'Replace key'})).not.toBeInTheDocument()
    expect(screen.queryByText(/stored in/i)).not.toBeInTheDocument()
    expect(screen.queryByLabelText('Steam Web API key')).not.toBeInTheDocument()
  })

  test('after Remove profile, the profile screen can replace the key and then validate', async () => {
    const saveKey = vi.fn(async () => {})
    const validate = vi.fn(async () => profilePreview)
    const clear = vi.fn(async () => profileSetupState())
    __setWailsMocks({
      GetAppState: vi.fn().mockResolvedValueOnce(dashboardState()).mockResolvedValue(profileSetupState()),
      ClearActiveUserData: clear,
      SaveAPIKey: saveKey,
      ValidateProfile: validate
    })
    const user = userEvent.setup()

    render(App)
    const dialog = await openClearDialog(user)
    await user.type(within(dialog).getByLabelText(/Type this exact value/), '76561198000000000')
    await user.click(within(dialog).getByRole('button', {name: 'Remove profile'}))
    expect(clear).toHaveBeenCalledWith(false, false)
    expect(await screen.findByRole('heading', {name: 'Connect your profile'})).toBeInTheDocument()

    await user.click(screen.getByRole('button', {name: 'Replace key'}))
    await user.type(keyField(), '  new-key  ')
    await user.click(screen.getByRole('button', {name: 'Save key'}))
    expect(saveKey).toHaveBeenCalledWith('new-key')
    await waitFor(() => expect(screen.queryByLabelText('Steam Web API key')).not.toBeInTheDocument())

    await user.type(screen.getByPlaceholderText(/SteamID64/), 'test-player')
    await user.click(screen.getByRole('button', {name: 'Validate'}))
    expect(validate).toHaveBeenCalledWith('test-player')
    expect(await screen.findByText('Profile found')).toBeInTheDocument()
  })
})

describe('App dashboard views', () => {
  test('switches views and filters suggestions by tag', async () => {
    __setWailsMocks({GetAppState: vi.fn(async () => dashboardState())})
    const user = userEvent.setup()

    render(App)

    expect(await screen.findByRole('heading', {name: 'Dashboard'})).toBeInTheDocument()
    expect(screen.getByRole('heading', {name: 'Hades'})).toBeInTheDocument()
    expect(screen.getByRole('heading', {name: 'Vampire Survivors'})).toBeInTheDocument()
    expect(screen.getByRole('button', {name: /Almost there\s+1/})).toBeInTheDocument()

    await user.click(screen.getByRole('button', {name: /Almost there\s+1/}))

    expect(screen.getByRole('heading', {name: 'Hades'})).toBeInTheDocument()
    expect(screen.queryByRole('heading', {name: 'Vampire Survivors'})).not.toBeInTheDocument()

    await user.click(screen.getByRole('button', {name: 'Clear tag filter'}))

    expect(screen.getByRole('heading', {name: 'Vampire Survivors'})).toBeInTheDocument()

    await user.click(screen.getByRole('button', {name: 'Completed'}))
    expect(await screen.findByRole('heading', {name: 'Portal'})).toBeInTheDocument()
    expect(screen.queryByRole('heading', {name: 'Hades'})).not.toBeInTheDocument()
    expect(screen.getByRole('button', {name: 'Completed'})).toHaveAttribute('aria-current', 'page')
    expect(screen.getByRole('button', {name: 'Not completed'})).not.toHaveAttribute('aria-current')
    expect(screen.getByRole('button', {name: 'Sync errors'})).not.toHaveAttribute('aria-current')

    await user.click(screen.getByRole('button', {name: 'Sync errors'}))
    expect(await screen.findByRole('heading', {name: 'Broken Game'})).toBeInTheDocument()
    expect(screen.getByText('HTTP 503')).toBeInTheDocument()
    expect(screen.getByRole('button', {name: 'Disable'})).toBeInTheDocument()

    await user.click(screen.getByRole('button', {name: 'Disabled'}))
    expect(await screen.findByRole('heading', {name: 'Hidden Game'})).toBeInTheDocument()
    expect(screen.getByRole('button', {name: 'Re-enable'})).toBeInTheDocument()

    await user.click(screen.getByRole('button', {name: 'Settings'}))
    expect(await screen.findByRole('heading', {name: 'Settings'})).toBeInTheDocument()
    expect(screen.getByText('/xdg/data/steam-achievement-tracker')).toBeInTheDocument()
    expect(screen.getByRole('button', {name: 'Remove profile'})).toBeInTheDocument()
  })

  test('disabling the last game of an active tag filter never renders the empty state', async () => {
    const almost = game({appid: 1, name: 'Almost Game', tags: ['almost_there']})
    const other = game({appid: 2, name: 'Other Game', tags: ['in_progress']})
    const disable = vi.fn(async () => dashboardState({suggestions: [other]}))
    __setWailsMocks({GetAppState: vi.fn(async () => dashboardState({suggestions: [almost, other]})), DisableGame: disable})
    const user = userEvent.setup()

    render(App)

    await user.click(await screen.findByRole('button', {name: /^Almost there\s+1$/}))
    expect(screen.queryByRole('heading', {name: 'Other Game'})).not.toBeInTheDocument()

    // Records every node added anywhere in the page while the disable lands. Read after the update settles.
    const records = []
    const observer = new MutationObserver((list) => records.push(...list))
    observer.observe(document.body, {childList: true, subtree: true})
    await fireEvent.contextMenu(screen.getByRole('heading', {name: 'Almost Game'}).closest('article'))
    await user.click(await screen.findByRole('button', {name: 'Disable game'}))
    await waitFor(() => expect(screen.getByRole('heading', {name: 'Other Game'})).toBeInTheDocument())
    records.push(...observer.takeRecords())
    observer.disconnect()

    expect(disable).toHaveBeenCalledWith(1, 0)
    const added = records.flatMap((record) => [...record.addedNodes])
    expect(added.some((node) => /No games match/.test(node.textContent ?? ''))).toBe(false)
  })

  test('searches within the active view and shows empty states', async () => {
    __setWailsMocks({GetAppState: vi.fn(async () => dashboardState())})
    const user = userEvent.setup()

    render(App)

    const search = await screen.findByPlaceholderText('Search games in this view')
    await user.type(search, 'missing title')

    expect(screen.getByText('No games match the current filters.')).toBeInTheDocument()

    await user.clear(search)
    await user.click(screen.getByRole('button', {name: 'Completed'}))
    await user.type(screen.getByPlaceholderText('Search games in this view'), 'missing title')

    expect(screen.getByText('No games match the current filters.')).toBeInTheDocument()
  })

  test('shows fresh sync failures as sync errors, not no achievements', async () => {
    __setWailsMocks({GetAppState: vi.fn(async () => dashboardState({warnings: [game({appid: 7, name: 'Fresh Failure', tags: ['sync_warning'], syncWarning: true, totalAchievements: 0, unlockedAchievements: 0, lastError: 'HTTP 503', lastErrorAt: '2026-05-22T10:00:00Z', lastSyncedAt: ''})]}))})
    const user = userEvent.setup()

    render(App)

    await user.click(await screen.findByRole('button', {name: 'Sync errors'}))
    const row = screen.getByRole('heading', {name: 'Fresh Failure'}).closest('article')

    expect(within(row).getAllByText('Sync error')).toHaveLength(2)
    expect(within(row).getByText('No previous sync data')).toBeInTheDocument()
    expect(within(row).queryByText('No achievements')).not.toBeInTheDocument()
  })

  test('shows playtime for no-achievement games when Steam reports it', async () => {
    __setWailsMocks({GetAppState: vi.fn(async () => dashboardState({suggestions: [game({appid: 8, name: 'Played No Achievements', tags: ['no_achievements'], totalAchievements: 0, unlockedAchievements: 0, playtimeForever: 75}), game({appid: 9, name: 'Unplayed No Achievements', tags: ['no_achievements', 'untouched'], totalAchievements: 0, unlockedAchievements: 0, playtimeForever: 0})]}))})

    render(App)

    const playedCard = (await screen.findByRole('heading', {name: 'Played No Achievements'})).closest('article')
    expect(within(playedCard).getAllByText('No achievements')).toHaveLength(1)
    expect(within(playedCard).getByText('1h 15m')).toBeInTheDocument()

    const unplayedCard = screen.getByRole('heading', {name: 'Unplayed No Achievements'}).closest('article')
    expect(within(unplayedCard).getAllByText('No achievements')).toHaveLength(1)
    expect(within(unplayedCard).queryByText('0m')).not.toBeInTheDocument()
  })

  test('clears active data through in-app confirmation modal', async () => {
    const clear = vi.fn(async () => profileSetupState())
    __setWailsMocks({
      GetAppState: vi.fn(async () => dashboardState()),
      ClearActiveUserData: clear
    })
    const user = userEvent.setup()

    render(App)

    await user.click(await screen.findByRole('button', {name: 'Settings'}))
    await user.click(screen.getByRole('button', {name: 'Remove profile'}))

    const dialog = screen.getByRole('dialog', {name: 'Remove active profile?'})
    expect(within(dialog).getByText('76561198000000000')).toBeInTheDocument()
    expect(within(dialog).getByRole('button', {name: 'Copy confirmation value'})).toBeInTheDocument()
    expect(within(dialog).getByRole('button', {name: 'Remove profile'})).toBeDisabled()

    await user.type(within(dialog).getByLabelText(/Type this exact value/), '76561198000000000')
    await user.click(within(dialog).getByRole('button', {name: 'Remove profile'}))

    expect(clear).toHaveBeenCalledOnce()
    expect(clear).toHaveBeenCalledWith(false, false)
    await waitFor(() => expect(screen.getByRole('heading', {name: 'Connect your profile'})).toBeInTheDocument())
  })

  test('calls game action handlers and refreshes dashboard state', async () => {
    const disable = vi.fn(async () => dashboardState({warnings: []}))
    const enable = vi.fn(async () => dashboardState({disabled: []}))
    __setWailsMocks({
      GetAppState: vi.fn(async () => dashboardState()),
      DisableGame: disable,
      EnableGame: enable
    })
    const user = userEvent.setup()

    render(App)

    await user.click(await screen.findByRole('button', {name: 'Sync errors'}))
    await user.click(screen.getByRole('button', {name: 'Disable'}))

    expect(disable).toHaveBeenCalledWith(4, 0)
    await waitFor(() => expect(screen.getByText('No sync errors.')).toBeInTheDocument())

    await user.click(screen.getByRole('button', {name: 'Disabled'}))
    await user.click(screen.getByRole('button', {name: 'Re-enable'}))

    expect(enable).toHaveBeenCalledWith(5, 0)
    await waitFor(() => expect(screen.getByText('No disabled games.')).toBeInTheDocument())
  })

  test('disables Re-enable while a game action is in flight', async () => {
    let finish
    const enable = vi.fn(() => new Promise((resolve) => { finish = () => resolve(dashboardState({disabled: []})) }))
    __setWailsMocks({GetAppState: vi.fn(async () => dashboardState()), EnableGame: enable})
    const user = userEvent.setup()

    render(App)

    await user.click(await screen.findByRole('button', {name: 'Disabled'}))
    const button = screen.getByRole('button', {name: 'Re-enable'})
    expect(button).toBeEnabled()
    await user.click(button)
    expect(enable).toHaveBeenCalledOnce()
    expect(screen.getByRole('button', {name: 'Re-enable'})).toBeDisabled()

    finish()
    await waitFor(() => expect(screen.getByText('No disabled games.')).toBeInTheDocument())
  })

  test('keys entries by entryKey so sibling sets of one app all render', async () => {
    __setWailsMocks({
      GetAppState: vi.fn(async () => dashboardState({
        suggestions: [
          game({appid: 10, groupId: 0, name: 'Team Fortress 2', totalAchievements: 40, unlockedAchievements: 20, completionPercent: 50}),
          game({appid: 10, groupId: 3, name: 'Team Fortress 2 – Scout', setName: 'Scout', totalAchievements: 9, unlockedAchievements: 1, completionPercent: 11}),
          game({appid: 10, groupId: 5, name: 'Team Fortress 2 – Pyro', setName: 'Pyro', totalAchievements: 9, unlockedAchievements: 0})
        ]
      }))
    })

    render(App)

    expect(await screen.findByRole('heading', {name: 'Team Fortress 2'})).toBeInTheDocument()
    expect(screen.getByRole('heading', {name: 'Team Fortress 2 – Scout'})).toBeInTheDocument()
    expect(screen.getByRole('heading', {name: 'Team Fortress 2 – Pyro'})).toBeInTheDocument()
    expect(screen.queryByText('Scout')).not.toBeInTheDocument()
    expect(screen.queryByText('Pyro')).not.toBeInTheDocument()
  })

  test('labels DLC set cards and explains the DLC-missing tag', async () => {
    __setWailsMocks({
      GetAppState: vi.fn(async () => dashboardState({
        suggestions: [
          game({appid: 4000, groupId: 1, name: 'PowerWash Simulator 2 – Pack', setName: 'PowerWash Simulator 2 – Pack', dlcAppId: 4173830, totalAchievements: 10, unlockedAchievements: 3, completionPercent: 30, tags: ['missing_achievements_in_dlc'], missingAchievementsInDLC: true})
        ]
      }))
    })

    render(App)

    const card = (await screen.findByRole('heading', {name: 'PowerWash Simulator 2 – Pack'})).closest('article')
    expect(within(card).getByText('DLC')).toBeInTheDocument()
    expect(within(card).getByText('Achievements in DLC').getAttribute('title')).toContain('card menu')
  })

  test('renders card tags in the same order as the filter chips', async () => {
    __setWailsMocks({
      GetAppState: vi.fn(async () => dashboardState({
        suggestions: [
          game({appid: 40, groupId: 2, dlcAppId: 4173840, name: 'Mixed Set', setName: 'Mixed Set', totalAchievements: 10, unlockedAchievements: 3, completionPercent: 30, playtimeForever: 60, tags: ['missing_cover_art', 'sync_warning', 'in_progress']})
        ],
        completed: [
          game({appid: 41, groupId: 1, dlcAppId: 4173841, name: 'Done Set', setName: 'Done Set', tags: ['missing_cover_art', 'completed', 'new_achievements_added'], isCompleted: true, completionPercent: 100, unlockedAchievements: 10, totalAchievements: 10})
        ]
      }))
    })
    const user = userEvent.setup()

    render(App)

    const mixedCard = (await screen.findByRole('heading', {name: 'Mixed Set'})).closest('article')
    expect(cardTagLabels(mixedCard)).toEqual(['In progress', 'Set', 'DLC', 'Missing cover art', 'Sync error'])

    await user.click(screen.getByRole('button', {name: 'Completed'}))
    const completedCard = (await screen.findByRole('heading', {name: 'Done Set'})).closest('article')
    expect(cardTagLabels(completedCard)).toEqual(['Completed', 'Set', 'DLC', 'Missing cover art'])
  })

  test('filter panel offers DLC with counts and filters on click', async () => {
    // Unowned DLC sets are not in Not completed (the backend lists them on Discovery), so none is fixtured here.
    __setWailsMocks({
      GetAppState: vi.fn(async () => dashboardState({
        suggestions: [
          game({appid: 4000, groupId: 1, name: 'DLC Owned Pack', setName: 'DLC Owned Pack', dlcAppId: 4173830, totalAchievements: 10, unlockedAchievements: 3, completionPercent: 30, playtimeForever: 60, tags: ['missing_achievements_in_dlc'], missingAchievementsInDLC: true}),
          game({appid: 4002, name: 'Base Game', totalAchievements: 20, unlockedAchievements: 16, completionPercent: 80, playtimeForever: 300, tags: ['almost_there']})
        ]
      }))
    })
    const user = userEvent.setup()

    render(App)

    const panel = await screen.findByLabelText('Filter not completed games by tag')
    const dlcOption = within(panel).getByRole('button', {name: /^DLC\s+1$/})
    expect(within(panel).getByRole('button', {name: /^Achievements in DLC\s+1$/})).toBeInTheDocument()
    expect(within(panel).getByRole('button', {name: /^All\s+2$/})).toBeInTheDocument()
    expect(within(panel).getByRole('button', {name: /^Set\s+1$/})).toBeInTheDocument()
    expect(within(panel).queryByRole('button', {name: /^Not owned/})).not.toBeInTheDocument()

    // Every DLC-bound set card shows the DLC chip, and the chip counts toward the filter.
    const ownedCard = screen.getByRole('heading', {name: 'DLC Owned Pack'}).closest('article')
    expect(within(ownedCard).getByText('DLC')).toBeInTheDocument()
    expect(within(screen.getByRole('heading', {name: 'Base Game'}).closest('article')).queryByText('DLC')).not.toBeInTheDocument()

    await user.click(dlcOption)
    expect(screen.getByRole('heading', {name: 'DLC Owned Pack'})).toBeInTheDocument()
    expect(screen.queryByRole('heading', {name: 'Base Game'})).not.toBeInTheDocument()

    await user.click(within(panel).getByRole('button', {name: 'Clear tag filter'}))
    expect(screen.getByRole('heading', {name: 'Base Game'})).toBeInTheDocument()
  })

  test('orders not completed filter chips like the Not completed groups', async () => {
    __setWailsMocks({
      GetAppState: vi.fn(async () => dashboardState({
        suggestions: [
          game({appid: 20, name: 'Late Sync', tags: ['sync_warning'], syncWarning: true}),
          game({appid: 21, name: 'Art Missing', tags: ['missing_cover_art']}),
          game({appid: 23, name: 'No Achievements Game', tags: ['no_achievements']}),
          game({appid: 24, name: 'Untouched Game', tags: ['untouched']}),
          game({appid: 25, name: 'Flagged DLC Set', groupId: 2, dlcAppId: 4173841, tags: ['missing_achievements_in_dlc'], missingAchievementsInDLC: true}),
          game({appid: 22, name: 'Passed Game', tags: ['not_interested'], notInterested: true}),
          game({appid: 26, name: 'Progress Game', tags: ['in_progress']}),
          game({appid: 27, name: 'Almost Game', tags: ['almost_there']}),
          game({appid: 28, name: 'New Achievements Game', tags: ['new_achievements_added']}),
          game({appid: 29, name: 'Unvetted Game', unvetted: true, tags: []})
        ]
      }))
    })

    render(App)

    const panel = await screen.findByLabelText('Filter not completed games by tag')
    expect(chipLabels(panel)).toEqual(['All', 'New achievements added', 'Almost there', 'In progress', 'Untouched', 'Unvetted', 'No achievements', 'Set', 'DLC', 'Achievements in DLC', 'Not interested', 'Missing cover art', 'Sync error'])
  })

  test('shows the Unvetted tag with hover text on unvetted cards and filters both views on it', async () => {
    __setWailsMocks({
      GetAppState: vi.fn(async () => dashboardState({
        suggestions: [
          game({appid: 50, name: 'Fresh Game', unvetted: true, tags: ['in_progress'], unlockedAchievements: 2, completionPercent: 20, playtimeForever: 10}),
          game({appid: 51, name: 'Old Game', tags: ['in_progress'], unlockedAchievements: 2, completionPercent: 20, playtimeForever: 10})
        ],
        completed: [
          game({appid: 52, name: 'Fresh Done', unvetted: true, tags: ['completed'], isCompleted: true, completionPercent: 100, unlockedAchievements: 5, totalAchievements: 5}),
          game({appid: 53, name: 'Old Done', tags: ['completed'], isCompleted: true, completionPercent: 100, unlockedAchievements: 5, totalAchievements: 5})
        ]
      }))
    })
    const user = userEvent.setup()

    render(App)

    const freshCard = (await screen.findByRole('heading', {name: 'Fresh Game'})).closest('article')
    expect(within(freshCard).getByText('Unvetted')).toHaveAttribute('title', 'New Steam app that Steam has not vetted yet')
    expect(within(screen.getByRole('heading', {name: 'Old Game'}).closest('article')).queryByText('Unvetted')).not.toBeInTheDocument()

    const panel = await screen.findByLabelText('Filter not completed games by tag')
    await user.click(within(panel).getByRole('button', {name: /^Unvetted\s+1$/}))
    expect(screen.getByRole('heading', {name: 'Fresh Game'})).toBeInTheDocument()
    expect(screen.queryByRole('heading', {name: 'Old Game'})).not.toBeInTheDocument()
    await user.click(within(panel).getByRole('button', {name: 'Clear tag filter'}))

    await user.click(screen.getByRole('button', {name: 'Completed'}))
    const donePanel = await screen.findByLabelText('Filter completed games by tag')
    expect(chipLabels(donePanel)).toEqual(['All', 'Unvetted'])
    const doneCard = (await screen.findByRole('heading', {name: 'Fresh Done'})).closest('article')
    expect(within(doneCard).getByText('Unvetted')).toBeInTheDocument()
    await user.click(within(donePanel).getByRole('button', {name: /^Unvetted\s+1$/}))
    expect(screen.getByRole('heading', {name: 'Fresh Done'})).toBeInTheDocument()
    expect(screen.queryByRole('heading', {name: 'Old Done'})).not.toBeInTheDocument()
  })

  test('gives the derived Set and DLC card tags their hover text', async () => {
    __setWailsMocks({
      GetAppState: vi.fn(async () => dashboardState({
        suggestions: [game({appid: 4000, groupId: 1, dlcAppId: 4173830, name: 'DLC Hover Set', setName: 'Pack', totalAchievements: 10, unlockedAchievements: 3, completionPercent: 30, tags: ['almost_there']})]
      }))
    })

    render(App)

    const row = (await screen.findByRole('heading', {name: 'DLC Hover Set'})).closest('article')
    expect(within(row).getByText('Set')).toHaveAttribute('title', 'Additional achievement set of this game')
    expect(within(row).getByText('DLC')).toHaveAttribute('title', 'Achievement set from DLC')
    expect(within(row).getByText('Almost there')).not.toHaveAttribute('title')
  })

  test('filters completed games by the tags their cards carry', async () => {
    __setWailsMocks({
      GetAppState: vi.fn(async () => dashboardState({
        completed: [
          game({appid: 6, name: 'Portal', tags: ['completed'], isCompleted: true, completionPercent: 100, unlockedAchievements: 15, totalAchievements: 15}),
          game({appid: 30, groupId: 1, name: 'Completed DLC Pack', setName: 'Completed DLC Pack', dlcAppId: 4173830, tags: ['completed'], isCompleted: true, completionPercent: 100, unlockedAchievements: 10, totalAchievements: 10}),
          game({appid: 31, name: 'Completed Missing Art', tags: ['completed', 'missing_cover_art'], isCompleted: true, completionPercent: 100, unlockedAchievements: 5, totalAchievements: 5}),
          game({appid: 32, name: 'Completed Stale Issue', tags: ['completed', 'new_achievements_added', 'missing_achievements_in_dlc'], isCompleted: true, completionPercent: 100, unlockedAchievements: 5, totalAchievements: 5})
        ]
      }))
    })
    const user = userEvent.setup()

    render(App)

    await user.click(await screen.findByRole('button', {name: 'Completed'}))

    const panel = await screen.findByLabelText('Filter completed games by tag')
    expect(chipLabels(panel)).toEqual(['All', 'Set', 'DLC', 'Missing cover art'])
    expect(within(panel).getByRole('button', {name: /^All\s+4$/})).toBeInTheDocument()
    expect(within(panel).getByRole('button', {name: /^Set\s+1$/})).toBeInTheDocument()
    expect(within(panel).getByRole('button', {name: /^DLC\s+1$/})).toBeInTheDocument()
    expect(within(panel).getByRole('button', {name: /^Missing cover art\s+1$/})).toBeInTheDocument()
    expect(within(screen.getByRole('heading', {name: 'Completed Stale Issue'}).closest('article')).queryByText('Achievements in DLC')).not.toBeInTheDocument()
    expect(within(screen.getByRole('heading', {name: 'Completed Stale Issue'}).closest('article')).queryByText('New achievements added')).not.toBeInTheDocument()

    await user.click(within(panel).getByRole('button', {name: /^DLC\s+1$/}))
    expect(screen.getByRole('heading', {name: 'Completed DLC Pack'})).toBeInTheDocument()
    expect(screen.queryByRole('heading', {name: 'Portal'})).not.toBeInTheDocument()
    expect(screen.queryByRole('heading', {name: 'Completed Missing Art'})).not.toBeInTheDocument()

    await user.type(screen.getByPlaceholderText('Search games in this view'), 'portal')
    expect(screen.getByText('No games match the current filters.')).toBeInTheDocument()

    await user.click(within(panel).getByRole('button', {name: 'Clear tag filter'}))
    expect(screen.getByRole('heading', {name: 'Portal'})).toBeInTheDocument()
    expect(screen.queryByRole('heading', {name: 'Completed DLC Pack'})).not.toBeInTheDocument()
  })

  test('Completed renders a bare grid with no section header, count or pill', async () => {
    __setWailsMocks({
      GetAppState: vi.fn(async () => dashboardState({
        completed: [game({appid: 6, name: 'Portal', tags: ['completed'], isCompleted: true, completionPercent: 100, unlockedAchievements: 15, totalAchievements: 15})]
      }))
    })
    const user = userEvent.setup()

    const {container} = render(App)

    await user.click(await screen.findByRole('button', {name: 'Completed'}))

    expect(await screen.findByRole('heading', {name: 'Portal'})).toBeInTheDocument()
    expect(screen.queryByRole('heading', {level: 2})).not.toBeInTheDocument()
    expect(container.querySelector('.section-block')).not.toBeInTheDocument()
    expect(container.querySelector('.pill')).not.toBeInTheDocument()
    expect(screen.queryByText(/\d+ results/)).not.toBeInTheDocument()
    expect(container.querySelector('.game-grid')).toBeInTheDocument()
  })

  test('resets the tag filter when switching between Not completed and Completed', async () => {
    // Both views carry a set card (groupId 1, so the 'set' tag), so the Set chip stays available after a switch
    // and only the reset in changeView can clear the active filter.
    __setWailsMocks({
      GetAppState: vi.fn(async () => dashboardState({
        suggestions: [
          game({appid: 30, groupId: 1, name: 'Hades – Expansion', setName: 'Expansion', tags: ['almost_there'], completionPercent: 86, unlockedAchievements: 43, totalAchievements: 50}),
          game({appid: 2, name: 'Vampire Survivors', tags: ['new_achievements_added'], completionPercent: 96, unlockedAchievements: 120, totalAchievements: 125})
        ],
        completed: [
          game({appid: 31, groupId: 1, name: 'Completed DLC Pack', setName: 'Completed DLC Pack', dlcAppId: 4173830, tags: ['completed'], isCompleted: true, completionPercent: 100, unlockedAchievements: 10, totalAchievements: 10})
        ]
      }))
    })
    const user = userEvent.setup()

    render(App)

    let notCompletedPanel = await screen.findByLabelText('Filter not completed games by tag')
    await user.click(within(notCompletedPanel).getByRole('button', {name: /^Set\s+1$/}))
    expect(screen.getByRole('heading', {name: 'Hades – Expansion'})).toBeInTheDocument()
    expect(screen.queryByRole('heading', {name: 'Vampire Survivors'})).not.toBeInTheDocument()
    expect(within(notCompletedPanel).getByRole('button', {name: /^Set\s+1$/})).toHaveAttribute('aria-pressed', 'true')

    await user.click(screen.getByRole('button', {name: 'Completed'}))
    expect(await screen.findByRole('heading', {name: 'Completed DLC Pack'})).toBeInTheDocument()
    const completedPanel = screen.getByLabelText('Filter completed games by tag')
    expect(within(completedPanel).getByRole('button', {name: /^All\s+1$/})).toHaveAttribute('aria-pressed', 'true')
    expect(within(completedPanel).getByRole('button', {name: /^Set\s+1$/})).toHaveAttribute('aria-pressed', 'false')
    expect(screen.queryByRole('button', {name: 'Clear tag filter'})).not.toBeInTheDocument()

    await user.click(within(completedPanel).getByRole('button', {name: /^Set\s+1$/}))
    expect(screen.getByRole('heading', {name: 'Completed DLC Pack'})).toBeInTheDocument()
    expect(within(completedPanel).getByRole('button', {name: /^Set\s+1$/})).toHaveAttribute('aria-pressed', 'true')

    await user.click(screen.getByRole('button', {name: 'Not completed'}))
    expect(await screen.findByRole('heading', {name: 'Vampire Survivors'})).toBeInTheDocument()
    notCompletedPanel = screen.getByLabelText('Filter not completed games by tag')
    expect(within(notCompletedPanel).getByRole('button', {name: /^All\s+2$/})).toHaveAttribute('aria-pressed', 'true')
    expect(within(notCompletedPanel).getByRole('button', {name: /^Set\s+1$/})).toHaveAttribute('aria-pressed', 'false')
    expect(screen.queryByRole('button', {name: 'Clear tag filter'})).not.toBeInTheDocument()
  })

  test('passes groupId to game actions from a set card', async () => {
    const toggle = vi.fn(async () => dashboardState())
    __setWailsMocks({
      GetAppState: vi.fn(async () => dashboardState({
        suggestions: [game({appid: 10, groupId: 3, name: 'Team Fortress 2 – Scout', setName: 'Scout', totalAchievements: 9, unlockedAchievements: 1, completionPercent: 11})]
      })),
      ToggleGameMissingAchievementsInDLC: toggle
    })
    const user = userEvent.setup()

    render(App)

    const card = (await screen.findByRole('heading', {name: 'Team Fortress 2 – Scout'})).closest('article')
    await fireEvent.contextMenu(card)
    await user.click(await screen.findByRole('button', {name: 'Flag missing achievements in DLC'}))

    expect(toggle).toHaveBeenCalledWith(10, 3)
  })

  test('labels context menu disable action as set for set cards and game otherwise', async () => {
    const disable = vi.fn(async () => dashboardState())
    __setWailsMocks({
      GetAppState: vi.fn(async () => dashboardState({
        suggestions: [
          game({appid: 10, groupId: 0, name: 'Team Fortress 2', totalAchievements: 40, unlockedAchievements: 20, completionPercent: 50}),
          game({appid: 10, groupId: 3, name: 'Team Fortress 2 – Scout', setName: 'Scout', totalAchievements: 9, unlockedAchievements: 1, completionPercent: 11})
        ]
      })),
      DisableGame: disable
    })
    const user = userEvent.setup()

    render(App)

    const gameCard = (await screen.findByRole('heading', {name: 'Team Fortress 2'})).closest('article')
    await fireEvent.contextMenu(gameCard)
    expect(await screen.findByRole('button', {name: 'Disable game'})).toBeInTheDocument()
    expect(screen.queryByRole('button', {name: 'Disable set'})).not.toBeInTheDocument()

    const setCard = screen.getByRole('heading', {name: 'Team Fortress 2 – Scout'}).closest('article')
    await fireEvent.contextMenu(setCard)
    await user.click(await screen.findByRole('button', {name: 'Disable set'}))

    expect(disable).toHaveBeenCalledWith(10, 3)
  })

  test('disables only the selected set when a game has several sets', async () => {
    const disable = vi.fn(async () => dashboardState({warnings: []}))
    __setWailsMocks({
      GetAppState: vi.fn(async () => dashboardState({
        warnings: [game({appid: 4, groupId: 2, name: 'Broken Set', setName: 'Broken Set', syncWarning: true, lastError: 'HTTP 503', lastSyncedAt: '2026-05-21T10:00:00Z'})]
      })),
      DisableGame: disable
    })
    const user = userEvent.setup()

    render(App)

    await user.click(await screen.findByRole('button', {name: 'Sync errors'}))
    await user.click(screen.getByRole('button', {name: 'Disable'}))

    expect(disable).toHaveBeenCalledWith(4, 2)
  })
})

// Cover assertions use what the user sees: the cover image source, or the Missing cover placeholder. The landscape
// layout for header/main covers is drawn by app.css from the cover-landscape class on .cover. jsdom does not apply
// that CSS, so the class is the only DOM signal and the landscape table test asserts it directly.
describe('GameCard cover art', () => {
  test('renders each cover kind with its own image url', async () => {
    const covers = [
      ['Header Cover', 'header', '/game-covers/1/header.jpg?v=1'],
      ['Main Cover', 'main', '/game-covers/1/main.jpg?v=1'],
      ['Library Cover', 'library', '/game-covers/1/library.jpg?v=1'],
      ['Hero Cover', 'hero', '/game-covers/1/hero.jpg?v=1']
    ]
    __setWailsMocks({
      GetAppState: vi.fn(async () => dashboardState({
        suggestions: covers.map(([name, coverKind, coverUrl], index) => game({appid: 11 + index, name, coverKind, coverUrl}))
      }))
    })

    render(App)

    for (const [name, , coverUrl] of covers) {
      const row = (await screen.findByRole('heading', {name})).closest('article')

      expect(row.querySelector('img')).toHaveAttribute('src', coverUrl)
      expect(within(row).queryByText('Missing cover')).not.toBeInTheDocument()
    }
  })

  test('shows the Missing cover placeholder and no image when no cover url exists', async () => {
    __setWailsMocks({
      GetAppState: vi.fn(async () => dashboardState({
        suggestions: [game({appid: 15, name: 'No Cover', coverKind: 'header', coverUrl: ''})]
      }))
    })

    render(App)

    const row = (await screen.findByRole('heading', {name: 'No Cover'})).closest('article')

    expect(within(row).getByText('Missing cover')).toBeInTheDocument()
    expect(row.querySelector('img')).toBeNull()
  })

  test.each([
    ['header', true],
    ['main', true],
    ['library', false],
    ['hero', false]
  ])('marks %s covers cover-landscape: %s', async (coverKind, landscape) => {
    __setWailsMocks({
      GetAppState: vi.fn(async () => dashboardState({
        suggestions: [game({appid: 16, name: 'Landscape Check', coverKind, coverUrl: `/game-covers/16/${coverKind}.jpg?v=1`})]
      }))
    })

    render(App)

    const row = (await screen.findByRole('heading', {name: 'Landscape Check'})).closest('article')
    expect(row.querySelector('.cover').classList.contains('cover-landscape')).toBe(landscape)
  })
})

describe('App Wails call failures', () => {
  // mocks is a factory so every test gets fresh vi.fn() instances; a shared object would carry call counts across tests.
  const cases = [
    {
      name: 'GetAppState on startup',
      mocks: () => ({GetAppState: rejecting()}),
      act: async () => {}
    },
    {
      name: 'RetryAPIKey',
      mocks: () => ({GetAppState: vi.fn(async () => missingKeyState()), RetryAPIKey: rejecting()}),
      act: async (user) => user.click(await screen.findByRole('button', {name: 'Retry key lookup'}))
    },
    {
      name: 'ValidateProfile',
      mocks: () => ({GetAppState: vi.fn(async () => profileSetupState()), ValidateProfile: rejecting()}),
      act: async (user) => {
        await user.type(await screen.findByPlaceholderText(/SteamID64/), 'test-player')
        await user.click(screen.getByRole('button', {name: 'Validate'}))
      }
    },
    {
      name: 'SaveProfile',
      mocks: () => ({
        GetAppState: vi.fn(async () => profileSetupState()),
        ValidateProfile: vi.fn(async () => ({steamId64: '76561198000000000', displayName: 'Test Player', avatarUrl: ''})),
        SaveProfile: rejecting()
      }),
      act: async (user) => {
        await user.type(await screen.findByPlaceholderText(/SteamID64/), 'test-player')
        await user.click(screen.getByRole('button', {name: 'Validate'}))
        await user.click(await screen.findByRole('button', {name: 'Save and sync'}))
      }
    },
    {
      name: 'SyncNow',
      mocks: () => ({GetAppState: vi.fn(async () => dashboardState()), SyncNow: rejecting()}),
      act: async (user) => user.click(await screen.findByRole('button', {name: 'Sync now'}))
    },
    {
      name: 'DisableGame',
      mocks: () => ({GetAppState: vi.fn(async () => dashboardState()), DisableGame: rejecting()}),
      act: async (user) => {
        await user.click(await screen.findByRole('button', {name: 'Sync errors'}))
        await user.click(screen.getByRole('button', {name: 'Disable'}))
      }
    },
    {
      name: 'EnableGame',
      mocks: () => ({GetAppState: vi.fn(async () => dashboardState()), EnableGame: rejecting()}),
      act: async (user) => {
        await user.click(await screen.findByRole('button', {name: 'Disabled'}))
        await user.click(screen.getByRole('button', {name: 'Re-enable'}))
      }
    },
    {
      name: 'MarkGamePreviouslyCompleted',
      mocks: () => ({GetAppState: vi.fn(async () => dashboardState()), MarkGamePreviouslyCompleted: rejecting()}),
      act: async (user) => {
        await openHadesMenu()
        await user.click(screen.getByRole('button', {name: 'Mark as previously completed'}))
      }
    },
    {
      name: 'ToggleGameMissingAchievementsInDLC',
      mocks: () => ({GetAppState: vi.fn(async () => dashboardState()), ToggleGameMissingAchievementsInDLC: rejecting()}),
      act: async (user) => {
        await openHadesMenu()
        await user.click(screen.getByRole('button', {name: 'Flag missing achievements in DLC'}))
      }
    },
    {
      name: 'ToggleGameNotInterested',
      mocks: () => ({GetAppState: vi.fn(async () => dashboardState()), ToggleGameNotInterested: rejecting()}),
      act: async (user) => {
        await openHadesMenu()
        await user.click(screen.getByRole('button', {name: 'Mark as not interested'}))
      }
    },
    {
      name: 'ClearActiveUserData',
      mocks: () => ({GetAppState: vi.fn(async () => dashboardState()), ClearActiveUserData: rejecting()}),
      act: async (user) => {
        const dialog = await openClearDialog(user)
        await user.type(within(dialog).getByLabelText(/Type this exact value/), '76561198000000000')
        await user.click(within(dialog).getByRole('button', {name: 'Remove profile'}))
      }
    }
  ]

  for (const {name, mocks, act} of cases) {
    test(`shows the error when ${name} rejects`, async () => {
      __setWailsMocks(mocks())
      const user = userEvent.setup()

      render(App)
      await act(user)

      expect(await screen.findByText(failureMessage)).toBeInTheDocument()
    })
  }

  test('clears the error once the next action succeeds', async () => {
    __setWailsMocks({
      GetAppState: vi.fn(async () => dashboardState()),
      SyncNow: vi.fn()
        .mockRejectedValueOnce(new RuntimeError(failureMessage))
        .mockResolvedValueOnce(syncingState(0))
    })
    const user = userEvent.setup()

    render(App)
    await user.click(await screen.findByRole('button', {name: 'Sync now'}))
    expect(await screen.findByText(failureMessage)).toBeInTheDocument()

    await user.click(screen.getByRole('button', {name: 'Sync now'}))

    expect(await screen.findByRole('button', {name: 'Syncing…'})).toBeDisabled()
    expect(screen.queryByText(failureMessage)).not.toBeInTheDocument()
  })
})

describe('App previously completed flag', () => {
  test('marks a game previously completed from the card menu and then offers to clear it', async () => {
    let manual = false
    const mark = vi.fn(async () => {
      manual = !manual
      return dashboardState({suggestions: [hadesGame({manualWasCompleted: manual})]})
    })
    __setWailsMocks({
      GetAppState: vi.fn(async () => dashboardState({suggestions: [hadesGame({manualWasCompleted: false})]})),
      MarkGamePreviouslyCompleted: mark
    })
    const user = userEvent.setup()

    render(App)
    await openHadesMenu()
    await user.click(await screen.findByRole('button', {name: 'Mark as previously completed'}))

    expect(mark).toHaveBeenCalledWith(1, 0)

    await openHadesMenu()
    await user.click(await screen.findByRole('button', {name: 'Clear previously completed flag'}))

    expect(mark).toHaveBeenCalledTimes(2)
    expect(mark).toHaveBeenLastCalledWith(1, 0)
  })

  test('keeps the card menu open and locked while the action runs', async () => {
    let resolveMark
    const mark = vi.fn(() => new Promise((resolve) => {
      resolveMark = resolve
    }))
    __setWailsMocks({GetAppState: vi.fn(async () => dashboardState()), MarkGamePreviouslyCompleted: mark})
    const user = userEvent.setup()

    render(App)
    await openHadesMenu()
    await user.click(await screen.findByRole('button', {name: 'Mark as previously completed'}))

    expect(screen.getByRole('button', {name: 'Mark as previously completed'})).toBeDisabled()
    expect(screen.getByRole('button', {name: 'Flag missing achievements in DLC'})).toBeDisabled()

    await user.keyboard('{Escape}')
    expect(screen.getByRole('menu')).toBeInTheDocument()

    resolveMark(dashboardState({suggestions: [hadesGame({manualWasCompleted: true})]}))
    await waitFor(() => expect(screen.queryByRole('menu')).not.toBeInTheDocument())
  })
})

describe('App not interested flag', () => {
  const hadesCard = () => screen.getByRole('heading', {name: 'Hades'}).closest('article')
  const menuLabels = () => within(screen.getByRole('menu')).getAllByRole('button').map((button) => button.textContent)
  const packCardEl = () => screen.getByRole('heading', {name: 'PowerWash Simulator 2 – Pack'}).closest('article')
  const pack = (overrides = {}) => discoveryCard({
    appid: 4000,
    groupId: 1,
    entryKey: '4000:1',
    name: 'PowerWash Simulator 2 – Pack',
    setName: 'Pack',
    gameName: 'PowerWash Simulator 2',
    playtimeForever: 620,
    totalAchievements: 12,
    globalAvgPercent: 38.5,
    completedSets: 2,
    ...overrides
  })

  test('marks a game not interested from the card menu and then offers to clear it', async () => {
    let flagged = false
    const toggle = vi.fn(async () => {
      flagged = !flagged
      return dashboardState({suggestions: [hadesGame({notInterested: flagged, tags: flagged ? ['almost_there', 'not_interested'] : ['almost_there']})]})
    })
    __setWailsMocks({
      GetAppState: vi.fn(async () => dashboardState({suggestions: [hadesGame()]})),
      ToggleGameNotInterested: toggle
    })
    const user = userEvent.setup()

    render(App)
    await openHadesMenu()
    await user.click(await screen.findByRole('button', {name: 'Mark as not interested'}))

    expect(toggle).toHaveBeenCalledWith(1, 0)
    await waitFor(() => expect(cardTagLabels(hadesCard())).toEqual(['Almost there', 'Not interested']))

    await openHadesMenu()
    await user.click(await screen.findByRole('button', {name: 'Clear not interested flag'}))

    expect(toggle).toHaveBeenCalledTimes(2)
    expect(toggle).toHaveBeenLastCalledWith(1, 0)
    await waitFor(() => expect(cardTagLabels(hadesCard())).toEqual(['Almost there']))
  })

  test('a Not completed flagged card shows the Not interested tag, and its chip filters on it', async () => {
    __setWailsMocks({
      GetAppState: vi.fn(async () => dashboardState({
        suggestions: [
          hadesGame({notInterested: true, tags: ['almost_there', 'not_interested']}),
          game({appid: 2, name: 'Vampire Survivors', tags: ['new_achievements_added']})
        ]
      }))
    })
    const user = userEvent.setup()

    render(App)

    const panel = await screen.findByLabelText('Filter not completed games by tag')
    expect(chipLabels(panel)).toEqual(['All', 'New achievements added', 'Almost there', 'Not interested'])
    expect(cardTagLabels(hadesCard())).toEqual(['Almost there', 'Not interested'])
    expect(within(hadesCard()).getByText('Not interested')).toHaveAttribute('title', 'You marked this set as not interesting. Set manually from the card menu.')

    await user.click(within(panel).getByRole('button', {name: /^Not interested\s+1$/}))
    expect(screen.getByRole('heading', {name: 'Hades'})).toBeInTheDocument()
    expect(screen.queryByRole('heading', {name: 'Vampire Survivors'})).not.toBeInTheDocument()
  })

  test('a completed flagged set shows no Not interested tag or chip, and its menu has no toggle', async () => {
    __setWailsMocks({
      GetAppState: vi.fn(async () => dashboardState({
        completed: [game({appid: 6, name: 'Portal', tags: ['completed', 'not_interested'], isCompleted: true, notInterested: true, completionPercent: 100, unlockedAchievements: 15, totalAchievements: 15})]
      }))
    })
    const user = userEvent.setup()

    render(App)
    await user.click(await screen.findByRole('button', {name: 'Completed'}))

    const portal = (await screen.findByRole('heading', {name: 'Portal'})).closest('article')
    expect(cardTagLabels(portal)).toEqual(['Completed'])
    expect(screen.queryByLabelText('Filter completed games by tag')).not.toBeInTheDocument()

    await fireEvent.contextMenu(portal)
    expect(menuLabels()).toEqual(['Disable game'])
  })

  test('a Discovery card menu offers only the not-interested toggle, which flags and clears the set', async () => {
    let flagged = false
    const toggle = vi.fn(async () => {
      flagged = !flagged
      return dashboardState({discovery: [pack({notInterested: flagged})]})
    })
    __setWailsMocks({
      GetAppState: vi.fn(async () => dashboardState({discovery: [pack()]})),
      ToggleGameNotInterested: toggle
    })
    const user = userEvent.setup()

    render(App)
    await user.click(await screen.findByRole('button', {name: 'DLC Discovery'}))
    await fireEvent.contextMenu(packCardEl())

    await screen.findByRole('menu')
    expect(menuLabels()).toEqual(['Mark as not interested'])
    await user.click(screen.getByRole('button', {name: 'Mark as not interested'}))

    expect(toggle).toHaveBeenCalledWith(4000, 1)
    await waitFor(() => expect(cardTagLabels(packCardEl())).toEqual(['Set', 'DLC', 'Not owned', 'Not interested']))

    await fireEvent.contextMenu(packCardEl())
    await screen.findByRole('menu')
    expect(menuLabels()).toEqual(['Clear not interested flag'])
    await user.click(screen.getByRole('button', {name: 'Clear not interested flag'}))

    expect(toggle).toHaveBeenCalledTimes(2)
    await waitFor(() => expect(cardTagLabels(packCardEl())).toEqual(['Set', 'DLC', 'Not owned']))
  })

  test('the Discovery tag filter offers only Not interested, with counts, and combines with search', async () => {
    __setWailsMocks({
      GetAppState: vi.fn(async () => dashboardState({
        discovery: [
          pack({notInterested: true}),
          pack({appid: 5000, groupId: 2, entryKey: '5000:2', name: 'Desert Pack', setName: 'Desert', gameName: 'Sand Game', globalAvgPercent: null, completedSets: 1})
        ]
      }))
    })
    const user = userEvent.setup()

    render(App)
    await user.click(await screen.findByRole('button', {name: 'DLC Discovery'}))

    const panel = await screen.findByLabelText('Filter discovery games by tag')
    expect(chipLabels(panel)).toEqual(['All', 'Not interested'])
    expect(within(panel).getByRole('button', {name: /^All\s+2$/})).toBeInTheDocument()
    expect(within(panel).getByRole('button', {name: /^Not interested\s+1$/})).toBeInTheDocument()

    await user.click(within(panel).getByRole('button', {name: /^Not interested\s+1$/}))
    expect(screen.getByRole('heading', {name: 'PowerWash Simulator 2 – Pack'})).toBeInTheDocument()
    expect(screen.queryByRole('heading', {name: 'Desert Pack'})).not.toBeInTheDocument()

    await user.type(screen.getByPlaceholderText('Search games in this view'), 'desert')
    expect(screen.getByText('No games match the current filters.')).toBeInTheDocument()

    await user.click(within(panel).getByRole('button', {name: 'Clear tag filter'}))
    expect(screen.getByRole('heading', {name: 'Desert Pack'})).toBeInTheDocument()
  })

  test('the Discovery tag filter resets to All when the last flagged card is cleared', async () => {
    let flagged = true
    const toggle = vi.fn(async () => {
      flagged = false
      return dashboardState({discovery: [pack(), pack({appid: 5000, groupId: 2, entryKey: '5000:2', name: 'Desert Pack', setName: 'Desert', gameName: 'Sand Game', globalAvgPercent: null, completedSets: 1})]})
    })
    __setWailsMocks({
      GetAppState: vi.fn(async () => dashboardState({
        discovery: [
          pack({notInterested: flagged}),
          pack({appid: 5000, groupId: 2, entryKey: '5000:2', name: 'Desert Pack', setName: 'Desert', gameName: 'Sand Game', globalAvgPercent: null, completedSets: 1})
        ]
      })),
      ToggleGameNotInterested: toggle
    })
    const user = userEvent.setup()

    render(App)
    await user.click(await screen.findByRole('button', {name: 'DLC Discovery'}))

    const panel = await screen.findByLabelText('Filter discovery games by tag')
    await user.click(within(panel).getByRole('button', {name: /^Not interested\s+1$/}))
    expect(screen.queryByRole('heading', {name: 'Desert Pack'})).not.toBeInTheDocument()

    await fireEvent.contextMenu(packCardEl())
    await screen.findByRole('menu')
    await user.click(screen.getByRole('button', {name: 'Clear not interested flag'}))

    expect(toggle).toHaveBeenCalledTimes(1)
    await waitFor(() => expect(chipLabels(panel)).toEqual(['All']))
    expect(within(panel).getByRole('button', {name: /^All\s+2$/})).toHaveAttribute('aria-pressed', 'true')
    expect(screen.queryByRole('button', {name: 'Clear tag filter'})).not.toBeInTheDocument()
    expect(screen.getByRole('heading', {name: 'PowerWash Simulator 2 – Pack'})).toBeInTheDocument()
    expect(screen.getByRole('heading', {name: 'Desert Pack'})).toBeInTheDocument()
  })

  test('the Discovery tag filter panel shows only the All chip while no card is flagged', async () => {
    __setWailsMocks({GetAppState: vi.fn(async () => dashboardState({discovery: [pack()]}))})
    const user = userEvent.setup()

    render(App)
    await user.click(await screen.findByRole('button', {name: 'DLC Discovery'}))

    const panel = await screen.findByLabelText('Filter discovery games by tag')
    expect(chipLabels(panel)).toEqual(['All'])
    expect(within(panel).getByRole('button', {name: /^All\s+1$/})).toBeInTheDocument()
    expect(within(panel).queryByRole('button', {name: /^Not interested/})).not.toBeInTheDocument()
  })

  test('the Discovery tag filter panel stays visible with an empty list', async () => {
    __setWailsMocks({GetAppState: vi.fn(async () => dashboardState({discovery: []}))})
    const user = userEvent.setup()

    render(App)
    await user.click(await screen.findByRole('button', {name: 'DLC Discovery'}))

    const panel = await screen.findByLabelText('Filter discovery games by tag')
    expect(chipLabels(panel)).toEqual(['All'])
    expect(within(panel).getByRole('button', {name: /^All\s+0$/})).toBeInTheDocument()
    expect(screen.getByText('No unowned DLC with achievements found.')).toBeInTheDocument()
  })

  test('the failed toggle on Discovery shows the error and keeps the card unflagged', async () => {
    __setWailsMocks({
      GetAppState: vi.fn(async () => dashboardState({discovery: [pack()]})),
      ToggleGameNotInterested: rejecting()
    })
    const user = userEvent.setup()

    render(App)
    await user.click(await screen.findByRole('button', {name: 'DLC Discovery'}))
    await fireEvent.contextMenu(packCardEl())
    await user.click(await screen.findByRole('button', {name: 'Mark as not interested'}))

    expect(await screen.findByText(failureMessage)).toBeInTheDocument()
    expect(cardTagLabels(packCardEl())).toEqual(['Set', 'DLC', 'Not owned'])
  })
})

describe('App card menu mouse behaviour', () => {
  const items = () => within(screen.getByRole('menu')).getAllByRole('button')
  // The menu for a suggestion card: Mark as previously completed, Flag missing achievements in DLC, Mark as not
  // interested, Disable game.
  const MARK = 'Mark as previously completed'
  const FLAG = 'Flag missing achievements in DLC'
  const NOT_INTERESTED = 'Mark as not interested'
  const DISABLE = 'Disable game'
  const hadesCard = () => screen.getByRole('heading', {name: 'Hades'}).closest('article')
  const vampireCard = () => screen.getByRole('heading', {name: 'Vampire Survivors'}).closest('article')

  async function renderDashboard(mocks = {}) {
    __setWailsMocks({GetAppState: vi.fn(async () => dashboardState()), ...mocks})
    render(App)
    await screen.findByRole('heading', {name: 'Hades'})
  }

  test('the menu lists the card\'s actions in order', async () => {
    await renderDashboard()

    await openHadesMenu()

    await screen.findByRole('menu')
    expect(items().map((item) => item.textContent)).toEqual([MARK, FLAG, NOT_INTERESTED, DISABLE])
  })

  test('the menu shows no game title, only action buttons', async () => {
    await renderDashboard()

    await openHadesMenu()

    const menu = await screen.findByRole('menu')
    expect(within(menu).queryByText('Hades')).not.toBeInTheDocument()
    expect(menu.children.length).toBeGreaterThan(0)
    expect(Array.from(menu.children).every((child) => child.tagName === 'BUTTON')).toBe(true)
  })

  test('a right click opens the menu at the pointer', async () => {
    await renderDashboard()

    await fireEvent.contextMenu(hadesCard(), {clientX: 100, clientY: 200})

    const menu = await screen.findByRole('menu')
    await waitFor(() => expect([menu.style.left, menu.style.top]).toEqual(['100px', '200px']))
  })

  // The container's click handler stops the click here, so the window's click-away (closeGameMenu) does not close the menu.
  test('a click on the menu padding keeps the menu open', async () => {
    const user = userEvent.setup()
    await renderDashboard()
    await openHadesMenu()
    const menu = await screen.findByRole('menu')

    await user.click(menu)
    expect(screen.getByRole('menu')).toBeInTheDocument()
  })

  test('a click elsewhere closes the menu', async () => {
    const user = userEvent.setup()
    await renderDashboard()
    await openHadesMenu()
    await screen.findByRole('menu')

    await user.click(screen.getByPlaceholderText('Search games in this view'))

    expect(screen.queryByRole('menu')).not.toBeInTheDocument()
  })

  // Hades and Vampire Survivors menus have identical labels, so the action must be checked against the appid it ran for.
  test('a right click on card B while card A\'s menu is open moves the menu to B', async () => {
    const disable = vi.fn(async () => dashboardState())
    const user = userEvent.setup()
    await renderDashboard({DisableGame: disable})
    await fireEvent.contextMenu(hadesCard(), {clientX: 100, clientY: 200})
    await screen.findByRole('menu')
    await waitFor(() => expect([screen.getByRole('menu').style.left, screen.getByRole('menu').style.top]).toEqual(['100px', '200px']))

    await fireEvent.contextMenu(vampireCard(), {clientX: 300, clientY: 400})

    expect(screen.getAllByRole('menu')).toHaveLength(1)
    await waitFor(() => expect([screen.getByRole('menu').style.left, screen.getByRole('menu').style.top]).toEqual(['300px', '400px']))
    await user.click(await screen.findByRole('button', {name: DISABLE}))

    expect(disable).toHaveBeenCalledWith(2, 0)
    expect(disable).not.toHaveBeenCalledWith(1, 0)
  })

  test('a right click on the same card while its menu is open moves the menu to the pointer instead of closing it', async () => {
    await renderDashboard()
    await fireEvent.contextMenu(hadesCard(), {clientX: 100, clientY: 200})
    const first = await screen.findByRole('menu')
    await waitFor(() => expect([first.style.left, first.style.top]).toEqual(['100px', '200px']))

    await fireEvent.contextMenu(hadesCard(), {clientX: 300, clientY: 400})

    const menu = await screen.findByRole('menu')
    expect(screen.getAllByRole('menu')).toHaveLength(1)
    await waitFor(() => expect([menu.style.left, menu.style.top]).toEqual(['300px', '400px']))
  })

  test('the menu survives a sync refresh and closes on Escape', async () => {
    const getState = vi.fn().mockImplementation(async () => dashboardState())
    const user = userEvent.setup()
    await renderDashboard({GetAppState: getState})
    await openHadesMenu()
    await screen.findByRole('menu')

    emitSyncChanged()
    await waitFor(() => expect(getState).toHaveBeenCalledTimes(2))
    await tick()

    expect(screen.getByRole('menu')).toBeInTheDocument()
    await user.keyboard('{Escape}')
    expect(screen.queryByRole('menu')).not.toBeInTheDocument()
  })

  test('a right click on card B while card A\'s action runs leaves the locked menu on A', async () => {
    let finish
    const user = userEvent.setup()
    await renderDashboard({MarkGamePreviouslyCompleted: vi.fn(() => new Promise((resolve) => (finish = resolve)))})
    await fireEvent.contextMenu(hadesCard(), {clientX: 100, clientY: 200})
    const menu = await screen.findByRole('menu')
    await waitFor(() => expect([menu.style.left, menu.style.top]).toEqual(['100px', '200px']))
    await user.click(await screen.findByRole('button', {name: MARK}))

    await fireEvent.contextMenu(vampireCard(), {clientX: 300, clientY: 400})

    expect(screen.getAllByRole('menu')).toHaveLength(1)
    expect(screen.getByRole('menu')).toBe(menu)
    expect([menu.style.left, menu.style.top]).toEqual(['100px', '200px'])
    finish(dashboardState())
    await waitFor(() => expect(screen.queryByRole('menu')).not.toBeInTheDocument())
  })

  // openGameMenu's guard runs even with no menu open: a right click on another row while a row's action runs must not
  // open a menu for it, and the locked state must stay clean.
  test('a right click on a sync-error row while another row\'s action runs opens no menu', async () => {
    let finish
    const disable = vi.fn(() => new Promise((resolve) => (finish = resolve)))
    const rowA = game({appid: 4, name: 'Broken A', tags: ['sync_warning'], syncWarning: true, lastError: 'HTTP 503', lastSyncedAt: '2026-05-21T10:00:00Z'})
    const rowB = game({appid: 8, name: 'Broken B', tags: ['sync_warning'], syncWarning: true, lastError: 'HTTP 503', lastSyncedAt: '2026-05-21T10:00:00Z'})
    __setWailsMocks({GetAppState: vi.fn(async () => dashboardState({warnings: [rowA, rowB]})), DisableGame: disable})
    const user = userEvent.setup()
    render(App)
    await user.click(await screen.findByRole('button', {name: 'Sync errors'}))
    const disableB = screen.getAllByRole('button', {name: 'Disable'})[1]

    try {
      await user.click(disableB)
      expect(disable).toHaveBeenCalledWith(8, 0)
      await fireEvent.contextMenu(screen.getByRole('heading', {name: 'Broken A'}).closest('article'))
      await tick()
      expect(screen.queryByRole('menu')).not.toBeInTheDocument()
    } finally {
      finish?.(dashboardState({warnings: [rowA]}))
    }
    await waitFor(() => expect(screen.queryByRole('heading', {name: 'Broken B'})).not.toBeInTheDocument())
    expect(screen.queryByRole('menu')).not.toBeInTheDocument()
  })

  // Another row's own Disable button runs before the window click handler, which cannot close a menu while an action
  // runs. The menu of row A must not stay behind, locked.
  test('clicking another sync-error row\'s Disable button while A\'s menu is open closes A\'s menu', async () => {
    let finish
    const disable = vi.fn(() => new Promise((resolve) => (finish = resolve)))
    const rowA = game({appid: 4, name: 'Broken A', tags: ['sync_warning'], syncWarning: true, lastError: 'HTTP 503', lastSyncedAt: '2026-05-21T10:00:00Z'})
    const rowB = game({appid: 8, name: 'Broken B', tags: ['sync_warning'], syncWarning: true, lastError: 'HTTP 503', lastSyncedAt: '2026-05-21T10:00:00Z'})
    __setWailsMocks({GetAppState: vi.fn(async () => dashboardState({warnings: [rowA, rowB]})), DisableGame: disable})
    const user = userEvent.setup()
    render(App)
    await user.click(await screen.findByRole('button', {name: 'Sync errors'}))
    await fireEvent.contextMenu(screen.getByRole('heading', {name: 'Broken A'}).closest('article'))
    await screen.findByRole('menu')
    const disableB = screen.getAllByRole('button', {name: 'Disable'})[1]

    try {
      await user.click(disableB)

      expect(disable).toHaveBeenCalledWith(8, 0)
      await tick()
      expect(screen.queryByRole('menu')).not.toBeInTheDocument()
      expect(disableB).toBeDisabled()
    } finally {
      finish?.(dashboardState({warnings: [rowA]}))
    }
    await waitFor(() => expect(screen.queryByRole('heading', {name: 'Broken B'})).not.toBeInTheDocument())
    expect(screen.queryByRole('menu')).not.toBeInTheDocument()
  })

  test('the sync errors and disabled lists keep their own action buttons', async () => {
    const user = userEvent.setup()
    await renderDashboard()

    await user.click(screen.getByRole('button', {name: 'Sync errors'}))
    expect(screen.getByRole('button', {name: 'Disable'})).toBeInTheDocument()

    await user.click(screen.getByRole('button', {name: 'Disabled'}))
    expect(screen.getByRole('button', {name: 'Re-enable'})).toBeInTheDocument()
  })
})

describe('App Escape and type-to-search', () => {
  test('a typed letter outside a field starts the view search', async () => {
    __setWailsMocks({GetAppState: vi.fn(async () => dashboardState())})
    const user = userEvent.setup()

    render(App)
    const search = await screen.findByPlaceholderText('Search games in this view')
    await user.keyboard('vamp')

    expect(search).toHaveFocus()
    expect(search).toHaveValue('vamp')
    expect(screen.getByRole('heading', {name: 'Vampire Survivors'})).toBeInTheDocument()
    expect(screen.queryByRole('heading', {name: 'Hades'})).not.toBeInTheDocument()
  })

  test('does not start a search from modified keys or Escape', async () => {
    __setWailsMocks({GetAppState: vi.fn(async () => dashboardState())})
    const user = userEvent.setup()

    render(App)
    const search = await screen.findByPlaceholderText('Search games in this view')
    await user.keyboard('{Control>}k{/Control}')
    await user.keyboard('{Escape}')

    expect(search).not.toHaveFocus()
    expect(search).toHaveValue('')
  })

  test('typing while a button has focus does not start a search', async () => {
    __setWailsMocks({GetAppState: vi.fn(async () => dashboardState())})
    const user = userEvent.setup()

    render(App)
    await screen.findByPlaceholderText('Search games in this view')
    // Focus on a tab in the title bar (a click would not move focus there: the bar cancels the mousedown).
    screen.getByRole('button', {name: 'Completed'}).focus()
    expect(screen.getByRole('button', {name: 'Completed'})).toHaveFocus()

    await user.keyboard('p')

    const search = screen.getByPlaceholderText('Search games in this view')
    expect(search).not.toHaveFocus()
    expect(search).toHaveValue('')
    expect(screen.getByRole('heading', {name: 'Hades'})).toBeInTheDocument()
  })

  test('typing on Settings does nothing, and search rebinds after returning to a list view', async () => {
    __setWailsMocks({GetAppState: vi.fn(async () => dashboardState())})
    const user = userEvent.setup()

    render(App)
    await user.click(await screen.findByRole('button', {name: 'Settings'}))
    expect(await screen.findByRole('heading', {name: 'Settings'})).toBeInTheDocument()
    // Move focus off the nav button so the key event targets document.body, the case the guard must allow.
    document.activeElement.blur()

    // Settings has no search input, so the keystroke must not start a search or throw.
    await user.keyboard('x')
    expect(screen.queryByPlaceholderText('Search games in this view')).not.toBeInTheDocument()
    expect(screen.getByRole('heading', {name: 'Settings'})).toBeInTheDocument()

    // Returning remounts the search input; it must be the element the handler focuses.
    await user.click(screen.getByRole('button', {name: 'Not completed'}))
    document.activeElement.blur()
    await user.keyboard('vamp')

    const search = screen.getByPlaceholderText('Search games in this view')
    expect(search).toHaveFocus()
    expect(search).toHaveValue('vamp')
    expect(screen.getByRole('heading', {name: 'Vampire Survivors'})).toBeInTheDocument()
    expect(screen.queryByRole('heading', {name: 'Hades'})).not.toBeInTheDocument()
  })

  test('Escape closes the card menu from inside the menu and from the page', async () => {
    __setWailsMocks({GetAppState: vi.fn(async () => dashboardState())})

    render(App)
    await openHadesMenu()
    const menu = await screen.findByRole('menu')
    await fireEvent.keyDown(menu, {key: 'Escape'})
    expect(screen.queryByRole('menu')).not.toBeInTheDocument()

    await openHadesMenu()
    await screen.findByRole('menu')
    await fireEvent.keyDown(document.body, {key: 'Escape'})
    expect(screen.queryByRole('menu')).not.toBeInTheDocument()
  })

  test('Escape in the search box closes the card menu', async () => {
    __setWailsMocks({GetAppState: vi.fn(async () => dashboardState())})
    const user = userEvent.setup()

    render(App)
    const search = await screen.findByPlaceholderText('Search games in this view')
    await openHadesMenu()
    await screen.findByRole('menu')
    search.focus()
    await user.keyboard('{Escape}')

    expect(screen.queryByRole('menu')).not.toBeInTheDocument()
  })
})

describe('App search clear button', () => {
  test('clicking it resets the filter to the unfiltered list and focuses the search', async () => {
    __setWailsMocks({GetAppState: vi.fn(async () => dashboardState())})
    const user = userEvent.setup()

    render(App)
    const search = await screen.findByPlaceholderText('Search games in this view')
    await user.type(search, 'vamp')
    expect(screen.queryByRole('heading', {name: 'Hades'})).not.toBeInTheDocument()

    await user.click(screen.getByRole('button', {name: 'Clear search'}))

    expect(search).toHaveValue('')
    expect(search).toHaveFocus()
    expect(screen.getByRole('heading', {name: 'Hades'})).toBeInTheDocument()
    expect(screen.getByRole('heading', {name: 'Vampire Survivors'})).toBeInTheDocument()
    expect(screen.queryByRole('button', {name: 'Clear search'})).not.toBeInTheDocument()
  })

  test('type-to-search still works after clearing with the button', async () => {
    __setWailsMocks({GetAppState: vi.fn(async () => dashboardState())})
    const user = userEvent.setup()

    render(App)
    await user.type(await screen.findByPlaceholderText('Search games in this view'), 'vamp')
    await user.click(screen.getByRole('button', {name: 'Clear search'}))
    document.activeElement.blur()
    await user.keyboard('had')

    const search = screen.getByPlaceholderText('Search games in this view')
    expect(search).toHaveFocus()
    expect(search).toHaveValue('had')
    expect(screen.getByRole('heading', {name: 'Hades'})).toBeInTheDocument()
    expect(screen.queryByRole('heading', {name: 'Vampire Survivors'})).not.toBeInTheDocument()
  })
})

describe('App clear-data confirmation', () => {
  test('Cancel closes the dialog without clearing and resets the typed value', async () => {
    const clear = vi.fn(async () => profileSetupState())
    __setWailsMocks({GetAppState: vi.fn(async () => dashboardState()), ClearActiveUserData: clear})
    const user = userEvent.setup()

    render(App)
    const dialog = await openClearDialog(user)
    await user.type(within(dialog).getByLabelText(/Type this exact value/), '7656')
    await user.click(within(dialog).getByRole('button', {name: 'Cancel'}))

    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    expect(clear).not.toHaveBeenCalled()
    expect(screen.getByRole('heading', {name: 'Dashboard'})).toBeInTheDocument()

    const reopened = await openClearDialog(user)
    expect(within(reopened).getByLabelText(/Type this exact value/)).toHaveValue('')
  })

  test('Escape closes the dialog without clearing', async () => {
    const clear = vi.fn(async () => profileSetupState())
    __setWailsMocks({GetAppState: vi.fn(async () => dashboardState()), ClearActiveUserData: clear})
    const user = userEvent.setup()

    render(App)
    await openClearDialog(user)
    await user.keyboard('{Escape}')

    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    expect(clear).not.toHaveBeenCalled()
  })

  test('Escape does not close the dialog while the clear runs', async () => {
    let finishClear
    const clear = vi.fn(() => new Promise((resolve) => {
      finishClear = resolve
    }))
    __setWailsMocks({GetAppState: vi.fn(async () => dashboardState()), ClearActiveUserData: clear})
    const user = userEvent.setup()

    render(App)
    const dialog = await openClearDialog(user)
    await user.type(within(dialog).getByLabelText(/Type this exact value/), '76561198000000000{Enter}')
    expect(clear).toHaveBeenCalledOnce()

    await user.keyboard('{Escape}')
    expect(screen.getByRole('dialog')).toBeInTheDocument()

    finishClear(profileSetupState())
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
  })

  test('a typed letter does not start the view search while the dialog is open, even if the view is a list view', async () => {
    __setWailsMocks({GetAppState: vi.fn(async () => dashboardState()), ClearActiveUserData: vi.fn()})
    const user = userEvent.setup()

    render(App)
    const dialog = await openClearDialog(user)
    // The tabs are disabled, but a click that still got through (a script, an assistive tool) must not be able to
    // turn the guard into the only thing standing between the dialog and the search box.
    await fireEvent.click(screen.getByRole('button', {name: 'Not completed'}))
    const search = screen.getByPlaceholderText('Search games in this view')

    await fireEvent.keyDown(dialog, {key: 'x'})

    expect(search).toHaveValue('')
    expect(search).not.toHaveFocus()
  })

  test('a failed clear re-reads the app state, because the backend may already have deleted the key', async () => {
    const getState = vi.fn().mockResolvedValueOnce(dashboardState()).mockResolvedValue(missingKeyState())
    __setWailsMocks({GetAppState: getState, ClearActiveUserData: rejecting()})
    const user = userEvent.setup()

    render(App)
    const dialog = await openClearDialog(user)
    await user.click(within(dialog).getByRole('switch', {name: 'Delete API key'}))
    await user.type(within(dialog).getByLabelText(/Type this exact value/), '76561198000000000')
    await user.click(within(dialog).getByRole('button', {name: 'Remove profile and key'}))

    expect(await screen.findByText(failureMessage)).toBeInTheDocument()
    await waitFor(() => expect(getState).toHaveBeenCalledTimes(2))
    expect(await screen.findByRole('heading', {name: 'Steam Web API key missing'})).toBeInTheDocument()
    // The dialog closes on failure so its backdrop does not hide the error banner.
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  })

  test.each([
    ['the display name', 'Test Player'],
    ['a value with a trailing space', '76561198000000000 '],
    ['a truncated value', '7656119800000000']
  ])('keeps clearing disabled and ignores Enter for %s', async (_label, typed) => {
    const clear = vi.fn(async () => profileSetupState())
    __setWailsMocks({GetAppState: vi.fn(async () => dashboardState()), ClearActiveUserData: clear})
    const user = userEvent.setup()

    render(App)
    const dialog = await openClearDialog(user)
    await user.type(within(dialog).getByLabelText(/Type this exact value/), typed)

    expect(within(dialog).getByRole('button', {name: 'Remove profile'})).toBeDisabled()
    await user.keyboard('{Enter}')

    expect(clear).not.toHaveBeenCalled()
    expect(screen.getByRole('dialog', {name: 'Remove active profile?'})).toBeInTheDocument()
  })

  test('Enter confirms once the exact value is typed', async () => {
    const clear = vi.fn(async () => profileSetupState())
    __setWailsMocks({GetAppState: vi.fn(async () => dashboardState()), ClearActiveUserData: clear})
    const user = userEvent.setup()

    render(App)
    const dialog = await openClearDialog(user)
    await user.type(within(dialog).getByLabelText(/Type this exact value/), '76561198000000000{Enter}')

    expect(clear).toHaveBeenCalledOnce()
    await waitFor(() => expect(screen.getByRole('heading', {name: 'Connect your profile'})).toBeInTheDocument())
  })

  // Each toggle maps to one boolean argument. Deleting the key returns a state without a key, so the setup screen takes over.
  test.each([
    {label: 'both toggles off', toggles: [], args: [false, false], button: 'Remove profile', next: profileSetupState, heading: 'Connect your profile'},
    {label: 'profile data only', toggles: ['Delete profile data'], args: [true, false], button: 'Remove profile and data', next: profileSetupState, heading: 'Connect your profile'},
    {label: 'API key only', toggles: ['Delete API key'], args: [false, true], button: 'Remove profile and key', next: missingKeyState, heading: 'Steam Web API key missing'},
    {label: 'both toggles on', toggles: ['Delete profile data', 'Delete API key'], args: [true, true], button: 'Remove profile, data and key', next: missingKeyState, heading: 'Steam Web API key missing'}
  ])('sends the toggle choices for $label and shows the screen the returned state selects', async ({toggles, args, button, next, heading}) => {
    const clear = vi.fn(async () => next())
    __setWailsMocks({GetAppState: vi.fn(async () => dashboardState()), ClearActiveUserData: clear})
    const user = userEvent.setup()

    render(App)
    const dialog = await openClearDialog(user)
    for (const name of toggles) await user.click(within(dialog).getByRole('switch', {name}))
    await user.type(within(dialog).getByLabelText(/Type this exact value/), '76561198000000000')
    await user.click(within(dialog).getByRole('button', {name: button}))

    expect(clear).toHaveBeenCalledOnce()
    expect(clear).toHaveBeenCalledWith(...args)
    expect(await screen.findByRole('heading', {name: heading})).toBeInTheDocument()
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  })
})

describe('App library sync settings', () => {
  function settingsState(settings) {
    return {...dashboardState(), settings}
  }

  test('saves toggled library settings and shows the returned state', async () => {
    const setSettings = vi.fn(async (includeUnvettedApps, includePlayedFreeGames) => settingsState({includeUnvettedApps, includePlayedFreeGames}))
    __setWailsMocks({
      GetAppState: vi.fn(async () => settingsState({includeUnvettedApps: true, includePlayedFreeGames: true})),
      SetLibrarySettings: setSettings
    })
    const user = userEvent.setup()

    render(App)
    await user.click(await screen.findByRole('button', {name: 'Settings'}))
    const unvetted = screen.getByRole('switch', {name: 'Include unvetted apps'})
    const playedFree = screen.getByRole('switch', {name: 'Include played free games'})
    expect(unvetted).toBeChecked()
    expect(playedFree).toBeChecked()

    await user.click(unvetted)

    expect(setSettings).toHaveBeenLastCalledWith(false, true)
    await waitFor(() => expect(unvetted).not.toBeChecked())
    expect(playedFree).toBeChecked()

    await user.click(playedFree)

    expect(setSettings).toHaveBeenLastCalledWith(false, false)
    await waitFor(() => expect(playedFree).not.toBeChecked())
    expect(setSettings).toHaveBeenCalledTimes(2)
    // Settings never start a sync, so the sync button stays idle.
    expect(screen.getByRole('button', {name: 'Sync now'})).toBeEnabled()
  })

  test('ignores toggle clicks while the save is in flight', async () => {
    let resolveSave
    const setSettings = vi.fn(() => new Promise((resolve) => {
      resolveSave = resolve
    }))
    __setWailsMocks({GetAppState: vi.fn(async () => dashboardState()), SetLibrarySettings: setSettings})
    const user = userEvent.setup()

    render(App)
    await user.click(await screen.findByRole('button', {name: 'Settings'}))
    await user.click(screen.getByRole('switch', {name: 'Include unvetted apps'}))

    const unvetted = screen.getByRole('switch', {name: 'Include unvetted apps'})
    const playedFree = screen.getByRole('switch', {name: 'Include played free games'})
    // Never `disabled`: that would dim the switch and drop focus mid-click.
    expect(unvetted).toBeEnabled()
    expect(unvetted).toHaveAttribute('aria-busy', 'true')
    expect(playedFree).toHaveAttribute('aria-busy', 'true')

    await user.click(playedFree)
    expect(playedFree).toBeChecked()
    expect(setSettings).toHaveBeenCalledTimes(1)

    resolveSave(settingsState({includeUnvettedApps: false, includePlayedFreeGames: true}))
    await waitFor(() => expect(unvetted).toHaveAttribute('aria-busy', 'false'))
    expect(unvetted).not.toBeChecked()
  })

  test('shows the error and keeps the stored setting when saving fails', async () => {
    __setWailsMocks({
      GetAppState: vi.fn(async () => dashboardState()),
      SetLibrarySettings: rejecting()
    })
    const user = userEvent.setup()

    render(App)
    await user.click(await screen.findByRole('button', {name: 'Settings'}))
    const unvetted = screen.getByRole('switch', {name: 'Include unvetted apps'})
    await user.click(unvetted)

    expect(await screen.findByText(failureMessage)).toBeInTheDocument()
    await waitFor(() => expect(unvetted).toBeChecked())
    expect(screen.getByRole('switch', {name: 'Include unvetted apps'})).toHaveAttribute('aria-busy', 'false')
  })
})

// cardTagLabels returns the tag chip labels rendered on one game card, in display order.
function cardTagLabels(card) {
  return Array.from(card.querySelectorAll('.tag-list .tag')).map((tag) => tag.textContent.trim())
}

// chipLabels returns the filter chip names in a tag filter panel, without counts.
function chipLabels(panel) {
  return within(panel).getAllByRole('button')
    .filter((button) => button.classList.contains('tag-filter'))
    .map((button) => button.textContent.replace(/\s*\d+$/, '').trim())
}

describe('App Discovery view', () => {
  const packCard = () => discoveryCard({
    appid: 4000,
    groupId: 1,
    entryKey: '4000:1',
    name: 'PowerWash Simulator 2 – Pack',
    setName: 'Pack',
    gameName: 'PowerWash Simulator 2',
    playtimeForever: 620,
    totalAchievements: 12,
    globalAvgPercent: 38.5,
    completedSets: 2
  })
  const otherCard = () => discoveryCard({
    appid: 5000,
    groupId: 2,
    entryKey: '5000:2',
    name: 'Desert Pack',
    setName: 'Desert',
    gameName: 'Sand Game',
    globalAvgPercent: null,
    completedSets: 1
  })

  test('the Discovery tab is third and shows the cards in backend order with no section header', async () => {
    __setWailsMocks({GetAppState: vi.fn(async () => dashboardState({discovery: [packCard(), otherCard()]}))})
    const user = userEvent.setup()

    render(App)

    const tabs = [...(await screen.findByRole('navigation', {name: 'Dashboard views'})).querySelectorAll('button')].map((button) => button.textContent)
    expect(tabs).toEqual(['Not completed', 'Completed', 'DLC Discovery', 'Sync errors', 'Disabled'])

    await user.click(screen.getByRole('button', {name: 'DLC Discovery'}))

    expect(await screen.findByRole('heading', {name: 'PowerWash Simulator 2 – Pack'})).toBeInTheDocument()
    expect(screen.getByRole('button', {name: 'DLC Discovery'})).toHaveAttribute('aria-current', 'page')
    expect(screen.queryByRole('heading', {name: 'DLC Discovery'})).not.toBeInTheDocument()
    expect(screen.queryByText(/ranked by completed sets/)).not.toBeInTheDocument()
    expect(screen.queryByText('2 results')).not.toBeInTheDocument()
    const headings = screen.getAllByRole('heading', {level: 3}).map((heading) => heading.textContent)
    expect(headings).toEqual(['PowerWash Simulator 2 – Pack', 'Desert Pack'])
    expect(screen.getByText('Missing avg unlock: 38.5%')).toBeInTheDocument()
    expect(screen.getAllByText(/Missing avg unlock/)).toHaveLength(1)
    expect(screen.queryByText(/sets? completed/)).not.toBeInTheDocument()
    expect(screen.queryByText(/Global avg/)).not.toBeInTheDocument()
    const articles = screen.getAllByRole('article')
    expect(articles.map((a) => [...a.querySelectorAll('.tag-list .tag')].map((tag) => tag.textContent))).toEqual([['Set', 'DLC', 'Not owned'], ['Set', 'DLC', 'Not owned']])
    expect(articles[0].querySelector('.progress')).toHaveAttribute('aria-label', '0 / 12')
    expect(articles[0].querySelector('.progress span')).toHaveTextContent('0%')
    expect(articles[0].querySelector('.bar').getAttribute('style')).toContain('width: 0%')
    expect(articles[0].querySelector('.meta')).toHaveTextContent('0 / 12')
    expect(articles[0].querySelector('.meta')).toHaveTextContent('10h 20m')
    expect(screen.queryByText('PowerWash Simulator 2')).not.toBeInTheDocument()
  })

  test('Discovery entries are not shown in Not completed', async () => {
    __setWailsMocks({GetAppState: vi.fn(async () => dashboardState({discovery: [packCard()]}))})

    render(App)

    expect(await screen.findByRole('heading', {name: 'Hades'})).toBeInTheDocument()
    expect(screen.queryByRole('heading', {name: 'PowerWash Simulator 2 – Pack'})).not.toBeInTheDocument()
  })

  test('the search matches the set title, the raw set name and the base game name', async () => {
    __setWailsMocks({GetAppState: vi.fn(async () => dashboardState({discovery: [packCard(), otherCard()]}))})
    const user = userEvent.setup()

    render(App)
    await user.click(await screen.findByRole('button', {name: 'DLC Discovery'}))
    const search = screen.getByPlaceholderText('Search games in this view')

    await user.type(search, 'sand')
    expect(screen.getByRole('heading', {name: 'Desert Pack'})).toBeInTheDocument()
    expect(screen.queryByRole('heading', {name: 'PowerWash Simulator 2 – Pack'})).not.toBeInTheDocument()

    await user.clear(search)
    await user.type(search, 'desert')
    expect(screen.getByRole('heading', {name: 'Desert Pack'})).toBeInTheDocument()
    expect(screen.queryByRole('heading', {name: 'PowerWash Simulator 2 – Pack'})).not.toBeInTheDocument()

    await user.clear(search)
    await user.type(search, 'powerwash simulator 2 – pack')
    expect(screen.getByRole('heading', {name: 'PowerWash Simulator 2 – Pack'})).toBeInTheDocument()
    expect(screen.queryByRole('heading', {name: 'Desert Pack'})).not.toBeInTheDocument()

    await user.clear(search)
    await user.type(search, 'zzz')
    expect(screen.getByText('No games match the current filters.')).toBeInTheDocument()
    expect(screen.queryByRole('heading', {name: 'Desert Pack'})).not.toBeInTheDocument()
  })

  test('shows the empty state when there are no unowned DLC sets', async () => {
    __setWailsMocks({GetAppState: vi.fn(async () => dashboardState({discovery: []}))})
    const user = userEvent.setup()

    render(App)
    await user.click(await screen.findByRole('button', {name: 'DLC Discovery'}))

    expect(screen.getByText('No unowned DLC with achievements found.')).toBeInTheDocument()
  })

  test('a right click on a card opens a menu with the not-interested toggle and no Disable item', async () => {
    __setWailsMocks({GetAppState: vi.fn(async () => dashboardState({discovery: [packCard()]}))})
    const user = userEvent.setup()

    render(App)
    await user.click(await screen.findByRole('button', {name: 'DLC Discovery'}))

    const card = screen.getByRole('heading', {name: 'PowerWash Simulator 2 – Pack'}).closest('article')
    await fireEvent.contextMenu(card)
    const menu = await screen.findByRole('menu')
    expect(within(menu).getAllByRole('button').map((button) => button.textContent)).toEqual(['Mark as not interested'])
    expect(within(menu).queryByRole('button', {name: /Disable|Re-enable/})).not.toBeInTheDocument()
  })

  test('a typed letter starts the search on Discovery', async () => {
    __setWailsMocks({GetAppState: vi.fn(async () => dashboardState({discovery: [packCard(), otherCard()]}))})
    const user = userEvent.setup()

    render(App)
    await user.click(await screen.findByRole('button', {name: 'DLC Discovery'}))
    document.activeElement.blur()
    await user.keyboard('desert')

    const search = screen.getByPlaceholderText('Search games in this view')
    expect(search).toHaveFocus()
    expect(search).toHaveValue('desert')
    expect(screen.getByRole('heading', {name: 'Desert Pack'})).toBeInTheDocument()
    expect(screen.queryByRole('heading', {name: 'PowerWash Simulator 2 – Pack'})).not.toBeInTheDocument()
  })
})
