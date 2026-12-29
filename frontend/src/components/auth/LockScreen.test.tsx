import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { LockScreen } from './LockScreen';
import { useAuthStore } from '../../stores/useAuthStore';
import { authApi } from '../../api/auth';
import { Session } from '../../types/api';

vi.mock('../../api/auth', () => ({
  authApi: { verifyPassword: vi.fn(), logout: vi.fn() },
}));
vi.mock('../../api/2fa', () => ({
  webauthnApi: { loginVerify: vi.fn() },
}));
vi.mock('../../api/pgp', () => ({
  pgpService: { clearKey: vi.fn() },
}));

const mockAuth = vi.mocked(authApi);

const session: Session = {
  id: 's1',
  email: 'me@example.com',
  username: 'me@example.com',
  accounts: [],
  createdAt: '',
  lastActiveAt: '',
};

describe('LockScreen', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    useAuthStore.setState({ session, isAuthenticated: true, isLocked: true, isLoading: false });
  });

  it('unlocks only after the password is verified', async () => {
    mockAuth.verifyPassword.mockResolvedValue({ verified: true });
    render(<LockScreen />);

    const input = screen.getByLabelText('Login password');
    fireEvent.change(input, { target: { value: 'correct-password' } });
    fireEvent.click(screen.getByRole('button', { name: 'Unlock' }));

    await waitFor(() => expect(useAuthStore.getState().isLocked).toBe(false));
    expect(mockAuth.verifyPassword).toHaveBeenCalledWith('correct-password');
  });

  it('keeps locked and shows an error when password verification fails', async () => {
    mockAuth.verifyPassword.mockRejectedValue(new Error('登入密碼不正確'));
    render(<LockScreen />);

    fireEvent.change(screen.getByLabelText('Login password'), { target: { value: 'wrong' } });
    fireEvent.click(screen.getByRole('button', { name: 'Unlock' }));

    expect(await screen.findByRole('alert')).toBeInTheDocument();
    expect(useAuthStore.getState().isLocked).toBe(true);
  });
});
