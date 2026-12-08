import { render, screen } from '@testing-library/react'
import { describe, expect, test } from 'vitest'
import { ApiError } from '../api/client.ts'
import { ApiErrorMessage } from './ApiErrorMessage.tsx'

describe('ApiErrorMessage', () => {
  test('shows the envelope message', () => {
    render(
      <ApiErrorMessage
        error={new ApiError(404, 'not_found', 'repository not found')}
      />,
    )

    expect(screen.getByRole('alert')).toHaveTextContent('repository not found')
  })

  test('says when to retry when the API sent Retry-After', () => {
    render(
      <ApiErrorMessage
        error={
          new ApiError(429, 'too_many_requests', 'Too many requests', {}, 42)
        }
      />,
    )

    expect(screen.getByRole('alert')).toHaveTextContent(
      'Too many requests. Try again in a minute.',
    )
  })
})
