-- What an administrator reads under "Access granted" for a mailbox is saved when the mailbox is
-- connected. The saved sentence named Settings, where the sending switches no longer are: since
-- migration 0750 each mailbox has its own.
update integrations
set scopes = array_replace(scopes,
    'Send a draft that the system wrote, only while automatic sending is switched on in Settings',
    'Send a draft that the system wrote, only while automatic sending is switched on for this mailbox')
where provider = 'gmail';
