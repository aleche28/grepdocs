import { FileSearch, LogIn } from 'lucide-react'
import { useEffect, useState } from 'react'
import { Navigate, useSearchParams } from 'react-router'
import {
  googleLoginUrl,
  parseLoginError,
  safeRedirectPath,
  useCurrentUser,
  type LoginErrorCode,
} from '../api/auth.ts'
import { Banner } from '../components/Banner.tsx'

// ?redirect= is the page the auth guard sent the user away from. ?error= is
// set by the API when a Google sign-in failed (see parseLoginError).
export function LoginPage() {
  const [searchParams, setSearchParams] = useSearchParams()
  const redirect = safeRedirectPath(searchParams.get('redirect'))
  const { isSuccess } = useCurrentUser()

  // Read once, on mount: the API's redirect is a full page load. State rather
  // than a value derived from the URL, which the effect below clears.
  const [error, setError] = useState<LoginErrorCode | null>(() =>
    parseLoginError(searchParams),
  )

  // Remove the error from the URL, so a refresh or a back navigation does not
  // show it again. The redirect stays, for the next attempt.
  useEffect(() => {
    if (!searchParams.has('error')) {
      return
    }
    const rest = new URLSearchParams(searchParams)
    rest.delete('error')
    setSearchParams(rest, { replace: true })
  }, [searchParams, setSearchParams])

  // Already signed in, e.g. a bookmarked /login or the back button. Not
  // `data`: when a session expires, the failed refetch keeps the previous
  // user in `data`, and bouncing on it would loop with the auth guard.
  if (isSuccess) {
    return <Navigate to={redirect} replace />
  }

  // Outside AppLayout, so there is no app shell: the page is one card.
  return (
    <main className="login">
      <div className="login-card">
        <p className="login-brand">
          <span className="app-mark">
            <FileSearch size={14} strokeWidth={2.2} />
          </span>
          GrepDocs
        </p>
        <h1>Sign in to GrepDocs</h1>
        <p className="login-lede">
          Browse and edit the Markdown documentation across your git
          repositories.
        </p>
        {error && (
          <Banner tone="error" onDismiss={() => setError(null)}>
            {loginErrorMessage(error)}
          </Banner>
        )}
        <a href={googleLoginUrl(redirect)} className="button primary">
          <LogIn size={15} />
          Sign in with Google
        </a>
        {redirect !== '/' && (
          <p className="login-note">
            You'll come back to the page you were on.
          </p>
        )}
      </div>
    </main>
  )
}

function loginErrorMessage(error: LoginErrorCode): string {
  switch (error) {
    case 'access_denied':
      return 'Sign-in was cancelled on Google.'
    case 'invalid_state':
      return 'The sign-in session expired. Try again.'
    case 'login_failed':
      return 'Google did not complete the sign-in. Try again.'
    case 'not_allowed':
      return "This Google account can't sign in to this GrepDocs instance. Ask its administrator for access."
    case 'server_error':
      return 'Something went wrong while signing in. Try again.'
  }
}
