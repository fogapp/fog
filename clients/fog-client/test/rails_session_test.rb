# frozen_string_literal: true

require "minitest/autorun"
require_relative "../lib/fog_client"
require_relative "../lib/fog_client/signin/rails"

# start_session! is called with expires_at: only by an adapter that takes it
# (rails.rb's header) — and an adapter with a Sorbet sig is read as written,
# not as sorbet-runtime's (*args, **kwargs, &blk) wrapper.
class RailsSessionTest < Minitest::Test
  Plain = Class.new { def start_session!(account, identity) = nil }
  Keyword = Class.new { def start_session!(account, identity, expires_at:) = nil }
  Optional = Class.new { def start_session!(account, identity, expires_at: nil) = nil }
  Splat = Class.new { def start_session!(account, identity, **opts) = nil }

  def takes?(klass) = FogClient::Signin::Rails.takes_expires_at?(klass.new)

  def test_reads_the_method_as_written
    refute takes?(Plain)
    assert takes?(Keyword)
    assert takes?(Optional)
    assert takes?(Splat)
  end

  # What sorbet-runtime does to a method with a sig, and what it answers
  # about the original.
  def test_looks_through_a_sorbet_wrapper
    original = Plain.instance_method(:start_session!)
    wrapped = Class.new { def start_session!(*args, **kwargs, &blk) = nil }
    signature = Struct.new(:method)
    utils = Module.new do
      define_singleton_method(:signature_for_method) { |_m| signature.new(original) }
    end
    stub_const_t(utils) { refute takes?(wrapped) }
  end

  # refresh_profile! is optional, and a failing one never fails a sign-in.
  def test_refresh_profile_is_optional_and_best_effort
    assert_nil FogClient::Signin::Rails.refresh_profile(Plain.new, :account, :identity)

    seen = []
    keeps = Class.new { define_method(:refresh_profile!) { |account, identity| seen << [account, identity] } }
    assert_nil FogClient::Signin::Rails.refresh_profile(keeps.new, :account, :identity)
    assert_equal [[:account, :identity]], seen

    fails = Class.new { def refresh_profile!(_account, _identity) = raise(ArgumentError, "no") }
    error = FogClient::Signin::Rails.refresh_profile(fails.new, :account, :identity)
    assert_kind_of ArgumentError, error
  end

  private

  def stub_const_t(utils)
    had = Object.const_defined?(:T)
    Object.const_set(:T, Module.new) unless had
    previous = T.const_defined?(:Utils, false) ? T.const_get(:Utils) : nil
    T.send(:remove_const, :Utils) if previous
    T.const_set(:Utils, utils)
    yield
  ensure
    T.send(:remove_const, :Utils)
    T.const_set(:Utils, previous) if previous
    Object.send(:remove_const, :T) unless had
  end
end
